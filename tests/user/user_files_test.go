package user_test

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/najm-x/nova/database/entities"
	"github.com/najm-x/nova/middleware"
	"github.com/najm-x/nova/modules/user/dto"
	"github.com/najm-x/nova/modules/user/handler"
	"github.com/najm-x/nova/modules/user/service"
	"github.com/najm-x/nova/pkg/storage"
)

type memStorage struct{ objs map[string][]byte }

func (m *memStorage) Put(_ context.Context, k string, d []byte, _ string) error {
	m.objs[k] = d
	return nil
}
func (m *memStorage) Get(_ context.Context, k string) ([]byte, error) {
	d, ok := m.objs[k]
	if !ok {
		return nil, storage.ErrObjectNotFound
	}
	return d, nil
}
func (m *memStorage) Delete(_ context.Context, k string) error { delete(m.objs, k); return nil }

// uploadPNG encrypts+stores a tiny PNG through the real uploader and returns its key.
func uploadPNG(t *testing.T, up *storage.SecureUploader) (string, []byte) {
	t.Helper()
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0}, 64)...)

	body := &bytes.Buffer{}
	w := multipart.NewWriter(body)
	hdr := textproto.MIMEHeader{}
	hdr.Set("Content-Disposition", `form-data; name="f"; filename="a.png"`)
	part, _ := w.CreatePart(hdr)
	_, _ = part.Write(png)
	_ = w.Close()

	r := multipart.NewReader(body, w.Boundary())
	form, err := r.ReadForm(1 << 20)
	if err != nil {
		t.Fatal(err)
	}
	key, err := up.Upload(context.Background(), "consumers/id", form.File["f"][0], storage.ImageTypes)
	if err != nil {
		t.Fatal(err)
	}
	return key, png
}

func TestAdminUserFiles(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := &memStorage{objs: map[string][]byte{}}
	up := storage.NewSecureUploader(store, make([]byte, 32))
	key, png := uploadPNG(t, up)

	repo := newMockUserRepo()
	consumerID := uuid.New()
	_ = repo.CreateUser(context.Background(), &entities.User{
		ID: consumerID, Phone: "770000001", Status: entities.StatusPending,
		Consumer: &entities.Consumer{UserID: consumerID, Name: "Consumer Name", IdNumber: "123456789", IdImage: key},
	})
	providerID := uuid.New()
	_ = repo.CreateUser(context.Background(), &entities.User{
		ID: providerID, Phone: "770000002", Status: entities.StatusPending,
		Provider: &entities.Provider{UserID: providerID, Name: "Provider Name"},
	})

	h := handler.NewUserHandler(service.NewUserService(repo), up)
	r := gin.New()
	r.Use(middleware.ErrorHandler())
	r.GET("/api/v1/admin/users/:id", h.GetUser)
	r.GET("/api/v1/admin/users/:id/with-images", h.GetUserWithImages)
	r.GET("/api/v1/admin/users/:id/files/:file_type", h.GetUserFile)

	do := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}

	t.Run("detail includes file url", func(t *testing.T) {
		w := do("/api/v1/admin/users/" + consumerID.String())
		if w.Code != 200 || !strings.Contains(w.Body.String(), dto.UserFileURL(consumerID.String(), "id_image")) {
			t.Fatalf("got %d %s", w.Code, w.Body.String())
		}
	})

	t.Run("with-images embeds decrypted data uri", func(t *testing.T) {
		w := do("/api/v1/admin/users/" + consumerID.String() + "/with-images")
		if w.Code != 200 {
			t.Fatalf("got %d %s", w.Code, w.Body.String())
		}
		var resp struct {
			Data dto.UserWithImagesResponse `json:"data"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		img := resp.Data.Images.IdImage
		if img == nil || img.ContentType != "image/png" || img.Size != len(png) ||
			!strings.HasPrefix(img.DataURI, "data:image/png;base64,") {
			t.Fatalf("unexpected image: %+v", img)
		}
		if resp.Data.Images.BusinessFile != nil {
			t.Fatal("expected no business file")
		}
	})

	t.Run("with-images for provider has empty images", func(t *testing.T) {
		w := do("/api/v1/admin/users/" + providerID.String() + "/with-images")
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"images":{}`) {
			t.Fatalf("got %d %s", w.Code, w.Body.String())
		}
	})

	t.Run("file endpoint streams raw bytes", func(t *testing.T) {
		w := do("/api/v1/admin/users/" + consumerID.String() + "/files/id_image")
		if w.Code != 200 || w.Header().Get("Content-Type") != "image/png" || !bytes.Equal(w.Body.Bytes(), png) {
			t.Fatalf("got %d %q", w.Code, w.Header().Get("Content-Type"))
		}
		if w.Header().Get("Cache-Control") != "private, no-store" {
			t.Fatal("missing cache-control")
		}
	})

	t.Run("file endpoint errors", func(t *testing.T) {
		cases := map[string]int{
			"/api/v1/admin/users/" + consumerID.String() + "/files/business_file": 404,
			"/api/v1/admin/users/" + providerID.String() + "/files/id_image":      404,
			"/api/v1/admin/users/" + consumerID.String() + "/files/other":         400,
			"/api/v1/admin/users/not-a-uuid/files/id_image":                       400,
			"/api/v1/admin/users/" + uuid.NewString() + "/files/id_image":         404,
		}
		for path, want := range cases {
			if w := do(path); w.Code != want {
				t.Errorf("%s: want %d got %d %s", path, want, w.Code, w.Body.String())
			}
		}
	})
}
