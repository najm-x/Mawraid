package handler

import (
	"encoding/base64"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/najm-x/nova/modules/user/dto"
	"github.com/najm-x/nova/modules/user/service"
	"github.com/najm-x/nova/pkg/respons"
	"github.com/najm-x/nova/pkg/storage"
)

type UserHandler struct {
	userService service.UserService
	uploader    *storage.SecureUploader
}

func NewUserHandler(userService service.UserService, uploader *storage.SecureUploader) *UserHandler {
	return &UserHandler{
		userService: userService,
		uploader:    uploader,
	}
}

// GetUserWithImages godoc
// @Summary      Get user info with decrypted images inline (admin)
// @Description  Same as GET /admin/users/{id} plus an `images` object holding the decrypted
// @Description  ID image / business file as base64 data URIs (usable directly in <img src>).
// @Tags         Admin Users
// @Produce      json
// @Param        id   path  string  true  "User ID (UUID)"
// @Success      200  {object}  respons.Response{data=dto.UserWithImagesResponse}
// @Failure      400  {object}  respons.Response
// @Failure      404  {object}  respons.Response
// @Router       /admin/users/{id}/with-images [get]
func (h *UserHandler) GetUserWithImages(ctx *gin.Context) {
	user, err := h.userService.GetUserDetail(ctx.Request.Context(), ctx.Param("id"))
	if err != nil {
		_ = ctx.Error(err)
		return
	}

	res := dto.UserWithImagesResponse{UserDetailResponse: *user}
	if c := user.Consumer; c != nil {
		if res.Images.IdImage, err = h.loadImage(ctx, c.IdImage); err != nil {
			_ = ctx.Error(err)
			return
		}
		if c.BusinessFile != nil {
			if res.Images.BusinessFile, err = h.loadImage(ctx, *c.BusinessFile); err != nil {
				_ = ctx.Error(err)
				return
			}
		}
	}
	respons.OK(ctx, res)
}

// loadImage downloads + decrypts a stored file. A missing key/object yields nil (not an error).
func (h *UserHandler) loadImage(ctx *gin.Context, key string) (*dto.UserImage, error) {
	if key == "" {
		return nil, nil
	}
	data, contentType, err := h.uploader.Download(ctx.Request.Context(), key)
	if err != nil {
		if errors.Is(err, storage.ErrFileNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &dto.UserImage{
		ContentType: contentType,
		Size:        len(data),
		DataURI:     "data:" + contentType + ";base64," + base64.StdEncoding.EncodeToString(data),
	}, nil
}

// GetUserFile godoc
// @Summary      Stream a user's decrypted file (admin)
// @Description  Returns the raw decrypted bytes (image/jpeg, image/png, image/webp or application/pdf).
// @Tags         Admin Users
// @Produce      image/jpeg,image/png,image/webp,application/pdf
// @Param        id         path  string  true  "User ID (UUID)"
// @Param        file_type  path  string  true  "id_image | business_file"
// @Success      200  {file}    binary
// @Failure      400  {object}  respons.Response
// @Failure      404  {object}  respons.Response
// @Router       /admin/users/{id}/files/{file_type} [get]
func (h *UserHandler) GetUserFile(ctx *gin.Context) {
	var p dto.UserFileParams
	if err := ctx.ShouldBindUri(&p); err != nil {
		_ = ctx.Error(respons.ErrBadRequest)
		return
	}

	user, err := h.userService.GetUserDetail(ctx.Request.Context(), p.ID)
	if err != nil {
		_ = ctx.Error(err)
		return
	}

	var key string
	if c := user.Consumer; c != nil {
		switch p.FileType {
		case dto.FileTypeIdImage:
			key = c.IdImage
		case dto.FileTypeBusinessFile:
			if c.BusinessFile != nil {
				key = *c.BusinessFile
			}
		}
	}

	data, contentType, err := h.uploader.Download(ctx.Request.Context(), key)
	if err != nil {
		_ = ctx.Error(err)
		return
	}

	ctx.Header("Cache-Control", "private, no-store")
	ctx.Header("X-Content-Type-Options", "nosniff")
	ctx.Header("Content-Disposition", "inline")
	ctx.Data(http.StatusOK, contentType, data)
}

// ListUsers godoc
// @Summary      List users by status (admin)
// @Description  Paginated list of users. Defaults to status=pending (new registrations).
// @Tags         Admin Users
// @Produce      json
// @Param        page      query  int     false  "Page number (default 1)"
// @Param        per_page  query  int     false  "Items per page (default 10, max 100)"
// @Param        status    query  string  false  "pending|docs|active|rejected|suspended (default pending)"
// @Success      200  {object}  respons.Response{data=[]dto.UserResponseBase}
// @Router       /admin/users [get]
func (h *UserHandler) ListUsers(ctx *gin.Context) {
	var q dto.ListUsersQuery
	if err := ctx.ShouldBindQuery(&q); err != nil {
		_ = ctx.Error(err)
		return
	}
	users, meta, err := h.userService.ListUsersByStatus(ctx.Request.Context(), q)
	if err != nil {
		_ = ctx.Error(err)
		return
	}
	respons.OKWithMeta(ctx, users, meta)
}

// GetUser godoc
// @Summary      Get registered user info (admin)
// @Tags         Admin Users
// @Produce      json
// @Param        id   path  string  true  "User ID (UUID)"
// @Success      200  {object}  respons.Response{data=dto.UserDetailResponse}
// @Failure      404  {object}  respons.Response
// @Router       /admin/users/{id} [get]
func (h *UserHandler) GetUser(ctx *gin.Context) {
	user, err := h.userService.GetUserDetail(ctx.Request.Context(), ctx.Param("id"))
	if err != nil {
		_ = ctx.Error(err)
		return
	}
	respons.OK(ctx, user)
}

// ChangeUserStatus godoc
// @Summary      Accept or block a user (admin)
// @Description  action=accept sets status to active; action=block sets status to rejected.
// @Tags         Admin Users
// @Accept       json
// @Produce      json
// @Param        id    path  string                       true  "User ID (UUID)"
// @Param        body  body  dto.ChangeUserStatusRequest  true  "Action"
// @Success      200  {object}  respons.Response{data=dto.UserResponseBase}
// @Failure      404  {object}  respons.Response
// @Failure      409  {object}  respons.Response
// @Router       /admin/users/{id}/status [patch]
func (h *UserHandler) ChangeUserStatus(ctx *gin.Context) {
	var req dto.ChangeUserStatusRequest
	if err := ctx.ShouldBindJSON(&req); err != nil {
		_ = ctx.Error(err)
		return
	}
	user, err := h.userService.ChangeUserStatus(ctx.Request.Context(), ctx.Param("id"), req.Action)
	if err != nil {
		_ = ctx.Error(err)
		return
	}
	respons.OK(ctx, user)
}

// CreateProviderType godoc
// @Summary      Create a provider type (admin)
// @Description  Creates a new provider category/type with a unique name and slug.
// @Tags         Admin Provider Types
// @Accept       json
// @Produce      json
// @Param        request  body      dto.CreateProviderTypeRequest  true  "Provider type payload"
// @Success      200      {object}  respons.Response{data=dto.ProviderTypeResponse}
// @Failure      400      {object}  respons.Response  "Invalid request body"
// @Failure      409      {object}  respons.Response  "Provider type already exists"
// @Failure      500      {object}  respons.Response  "Internal server error"
// @Router       /admin/provider-types [post]
func (h *UserHandler) CreateProviderType(ctx *gin.Context) {
	var req dto.CreateProviderTypeRequest
	if err := ctx.ShouldBindJSON(&req); err != nil {
		_ = ctx.Error(respons.ErrBadRequest)
		return
	}

	pt, err := h.userService.CreateProviderType(ctx.Request.Context(), req)
	if err != nil {
		_ = ctx.Error(err)
		return
	}

	respons.OK(ctx, pt)
}

// ListProviderTypes godoc
// @Summary      List provider types
// @Description  Returns all available provider types.
// @Tags         Provider Types
// @Produce      json
// @Success      200  {object}  respons.Response{data=[]dto.ProviderTypeResponse}
// @Failure      500  {object}  respons.Response  "Internal server error"
// @Router       /provider-types [get]
func (h *UserHandler) ListProviderTypes(ctx *gin.Context) {
	types, err := h.userService.GetProviderTypes(ctx.Request.Context())
	if err != nil {
		_ = ctx.Error(err)
		return
	}

	respons.OK(ctx, types)
}
