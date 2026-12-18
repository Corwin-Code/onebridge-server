package handler

import (
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// AnnouncementHandler handles user announcement operations
type AnnouncementHandler struct {
	announcementService *service.AnnouncementService
}

// NewAnnouncementHandler creates a new user announcement handler
func NewAnnouncementHandler(announcementService *service.AnnouncementService) *AnnouncementHandler {
	return &AnnouncementHandler{
		announcementService: announcementService,
	}
}

// List handles listing announcements visible to current user
// GET /api/v1/announcements
func (h *AnnouncementHandler) List(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not found in context")
		return
	}

	unreadOnly := parseBoolQuery(c.Query("unread_only"))

	items, err := h.announcementService.ListForUser(c.Request.Context(), subject.UserID, unreadOnly)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	out := make([]dto.UserAnnouncement, 0, len(items))
	for i := range items {
		out = append(out, *dto.UserAnnouncementFromService(&items[i]))
	}
	response.Success(c, out)
}

// MarkRead marks an announcement as read for current user
// POST /api/v1/announcements/:id/read
func (h *AnnouncementHandler) MarkRead(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not found in context")
		return
	}

	announcementID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || announcementID <= 0 {
		response.BadRequest(c, "Invalid announcement ID")
		return
	}

	if err := h.announcementService.MarkRead(c.Request.Context(), subject.UserID, announcementID); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, gin.H{"message": "ok"})
}

func announcementTime(a service.Announcement) time.Time {
	when := a.CreatedAt
	if a.PublishedAt != nil {
		when = *a.PublishedAt
	}
	if a.StartsAt != nil && a.StartsAt.After(when) {
		when = *a.StartsAt
	}
	return when
}

// ConsoleList uses the same targeting and read receipts as the native editor.
func (h *AnnouncementHandler) ConsoleList(c *gin.Context) {
	user, ok := bridgeUser(c)
	if !ok {
		return
	}
	items, err := h.announcementService.ListForUser(c.Request.Context(), user, false)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	type notice struct {
		ID        int64     `json:"id"`
		Title     string    `json:"title"`
		Category  string    `json:"category"`
		Content   string    `json:"content"`
		Published time.Time `json:"published_at"`
		Read      bool      `json:"read"`
	}
	out := make([]notice, 0, len(items))
	for _, item := range items {
		a := item.Announcement
		when := announcementTime(a)
		out = append(out, notice{a.ID, a.Title, a.Category, a.Content, when, item.ReadAt != nil})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Published.Equal(out[j].Published) {
			return out[i].ID > out[j].ID
		}
		return out[i].Published.After(out[j].Published)
	})
	c.Header("Cache-Control", "private, no-store")
	response.Success(c, gin.H{"items": out})
}

func (h *AnnouncementHandler) ReadAllConsole(c *gin.Context) {
	user, ok := bridgeUser(c)
	if !ok {
		return
	}
	if err := h.announcementService.MarkAllVisibleRead(c.Request.Context(), user); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.ConsoleList(c)
}

func parseBoolQuery(v string) bool {
	switch strings.TrimSpace(strings.ToLower(v)) {
	case "1", "true", "yes", "y", "on":
		return true
	default:
		return false
	}
}
