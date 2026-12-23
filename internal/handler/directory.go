package handler

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	apprepo "github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

const directorySearchLimit = 20

// directorySearcher is the directory lookup used by tenant admin search/add.
type directorySearcher interface {
	Search(ctx context.Context, query string, limit int) ([]service.DirectoryMember, error)
}

// DirectoryHandler exposes tenant directory search and direct-add routes.
// Route guards (Admin+ and PathTenantMatch) live in RegisterTenantRoutes.
type DirectoryHandler struct {
	directory     directorySearcher
	userService   interfaces.UserService
	memberService interfaces.TenantMemberService
}

// NewDirectoryHandler wires directory search with user provisioning and membership.
func NewDirectoryHandler(
	directory directorySearcher,
	userService interfaces.UserService,
	memberService interfaces.TenantMemberService,
) *DirectoryHandler {
	return &DirectoryHandler{
		directory:     directory,
		userService:   userService,
		memberService: memberService,
	}
}

type directorySearchItem struct {
	UserID        string `json:"userid"`
	Name          string `json:"name"`
	AlreadyMember bool   `json:"already_member"`
}

type addMemberFromDirectoryRequest struct {
	Q      string `json:"q"`
	UserID string `json:"userid"`
}

func writeDirectoryError(c *gin.Context, status int, message string) {
	c.JSON(status, gin.H{"success": false, "message": message})
}

// SearchTenantDirectory searches the company directory for the current tenant.
// Empty q returns an empty list and does not call the directory client.
// Route: GET /tenants/:id/directory/search?q=
func (h *DirectoryHandler) SearchTenantDirectory(c *gin.Context) {
	ctx := c.Request.Context()
	tenantID, ok := parseTenantIDFromPath(c)
	if !ok {
		return
	}

	q := strings.TrimSpace(c.Query("q"))
	if q == "" {
		c.JSON(http.StatusOK, gin.H{"success": true, "items": []directorySearchItem{}})
		return
	}

	hits, err := h.directory.Search(ctx, q, directorySearchLimit)
	if err != nil {
		if errors.Is(err, service.ErrDirectoryUnavailable) {
			writeDirectoryError(c, http.StatusServiceUnavailable, "directory_unavailable")
			return
		}
		logger.Errorf(ctx, "directory search failed: tenant=%d err=%v", tenantID, err)
		writeDirectoryError(c, http.StatusServiceUnavailable, "directory_unavailable")
		return
	}

	items := make([]directorySearchItem, 0, len(hits))
	for _, hit := range hits {
		already, lookupErr := h.isActiveMemberByUsername(ctx, hit.UserID, tenantID)
		if lookupErr != nil {
			logger.Errorf(ctx, "directory search membership lookup failed: tenant=%d userid=%s err=%v",
				tenantID, hit.UserID, lookupErr)
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "internal_error"})
			return
		}
		items = append(items, directorySearchItem{
			UserID:        hit.UserID,
			Name:          hit.Name,
			AlreadyMember: already,
		})
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "items": items})
}

// AddMemberFromDirectory provisions a directory hit and adds them as viewer.
// Route: POST /tenants/:id/members/from-directory
func (h *DirectoryHandler) AddMemberFromDirectory(c *gin.Context) {
	ctx := c.Request.Context()
	tenantID, ok := parseTenantIDFromPath(c)
	if !ok {
		return
	}

	var req addMemberFromDirectoryRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeDirectoryError(c, http.StatusBadRequest, "invalid_request")
		return
	}
	q := strings.TrimSpace(req.Q)
	userid := strings.TrimSpace(req.UserID)
	if q == "" || userid == "" {
		writeDirectoryError(c, http.StatusBadRequest, "invalid_request")
		return
	}

	hits, err := h.directory.Search(ctx, q, directorySearchLimit)
	if err != nil {
		if errors.Is(err, service.ErrDirectoryUnavailable) {
			writeDirectoryError(c, http.StatusServiceUnavailable, "directory_unavailable")
			return
		}
		logger.Errorf(ctx, "directory add search failed: tenant=%d err=%v", tenantID, err)
		writeDirectoryError(c, http.StatusServiceUnavailable, "directory_unavailable")
		return
	}

	matched := false
	for _, hit := range hits {
		if hit.UserID == userid {
			matched = true
			break
		}
	}
	if !matched {
		writeDirectoryError(c, http.StatusBadRequest, "directory_user_not_in_result")
		return
	}

	user, err := h.userService.ProvisionWeComUser(ctx, userid)
	if err != nil || user == nil {
		logger.Errorf(ctx, "directory provision failed: tenant=%d userid=%s err=%v", tenantID, userid, err)
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "internal_error"})
		return
	}

	membership, err := h.memberService.GetMembership(ctx, user.ID, tenantID)
	if err != nil {
		logger.Errorf(ctx, "directory membership lookup failed: tenant=%d user=%s err=%v", tenantID, user.ID, err)
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "internal_error"})
		return
	}
	if membership != nil {
		writeDirectoryError(c, http.StatusConflict, "already_member")
		return
	}

	inviterID, _ := types.UserIDFromContext(ctx)
	var invitedBy *string
	if inviterID != "" {
		invitedBy = &inviterID
	}
	if _, err := h.memberService.AddMember(ctx, user.ID, tenantID, types.TenantRoleViewer, invitedBy); err != nil {
		logger.Errorf(ctx, "directory AddMember failed: tenant=%d user=%s err=%v", tenantID, user.ID, err)
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "internal_error"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"success": true})
}

func (h *DirectoryHandler) isActiveMemberByUsername(ctx context.Context, userid string, tenantID uint64) (bool, error) {
	user, err := h.lookupDirectoryUser(ctx, userid)
	if err != nil {
		return false, err
	}
	if user == nil {
		return false, nil
	}
	membership, err := h.memberService.GetMembership(ctx, user.ID, tenantID)
	if err != nil {
		return false, err
	}
	return membership != nil, nil
}

// lookupDirectoryUser finds the local account for a directory userid.
// Search must not rename legacy wecom_<userid> rows; login and add do that.
func (h *DirectoryHandler) lookupDirectoryUser(ctx context.Context, userid string) (*types.User, error) {
	user, err := h.userService.GetUserByUsername(ctx, userid)
	if err == nil && user != nil {
		return user, nil
	}
	if err != nil && !errors.Is(err, apprepo.ErrUserNotFound) && !errors.Is(err, service.ErrUserNotFound) {
		return nil, err
	}
	legacy, legacyErr := h.userService.GetUserByUsername(ctx, "wecom_"+userid)
	if legacyErr != nil {
		if errors.Is(legacyErr, apprepo.ErrUserNotFound) || errors.Is(legacyErr, service.ErrUserNotFound) {
			return nil, nil
		}
		return nil, legacyErr
	}
	return legacy, nil
}
