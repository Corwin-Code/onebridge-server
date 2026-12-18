package handler

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/clientbridge"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/gin-gonic/gin"
	"golang.org/x/mod/semver"
)

// Informational only. No external lookup, update feed or executable URL.
const desktopRelease = "1.0.0"
const desktopHighlights = "快捷指令、菜单栏切换模型与用量趋势体验优化。"

func (h *ClientBridgeHandler) DesktopVersion(c *gin.Context) {
	c.Header("Cache-Control", "no-cache")
	response.Success(c, gin.H{"latest_version": desktopRelease, "highlights": []string{desktopHighlights}, "download_url": "https://onebridge.site/downloads"})
}

func (h *ClientBridgeHandler) Notifications(announcements *AnnouncementHandler) gin.HandlerFunc {
	return func(c *gin.Context) {
		user, ok := bridgeUser(c)
		if !ok {
			return
		}
		ctx := c.Request.Context()
		version := c.Query("desktop_version")
		if version != "" && (len(version) > 64 || !semver.IsValid("v"+version)) {
			response.BadRequest(c, "Invalid desktop version")
			return
		}
		items, err := announcements.announcementService.ListForUser(ctx, user, false)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		var news []clientbridge.Notification
		for _, item := range items {
			a := item.Announcement
			news = append(news, clientbridge.Notification{ID: fmt.Sprintf("announcement-%d", a.ID), Category: "announcement", Title: a.Title, Content: a.Content, Published: announcementTime(a), Read: item.ReadAt != nil})
		}
		if version != "" && semver.Compare("v"+version, "v"+desktopRelease) < 0 {
			news = append(news, clientbridge.Notification{ID: "desktop-" + desktopRelease, Category: "update", Title: "桌面端有新版本", Content: desktopHighlights, Published: time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)})
		}
		visible, err := h.store.Notifications(ctx, user, news)
		if err != nil {
			bridgeFailure(c, err)
			return
		}
		if c.Request.Method != http.MethodGet {
			id := c.Param("id")
			ids := make([]string, 0, len(visible))
			for _, n := range visible {
				if id == "" || n.ID == id {
					ids = append(ids, n.ID)
				}
			}
			if id != "" && len(ids) == 0 {
				response.NotFound(c, "Notification not found")
				return
			}
			// Keep the pre-existing announcement view and its readership
			// reports in sync. Never acknowledge an inaccessible ID.
			if c.Request.Method == http.MethodPost {
				if id == "" {
					err = announcements.announcementService.MarkAllVisibleRead(ctx, user)
				} else if raw, ok := strings.CutPrefix(id, "announcement-"); ok {
					var key int64
					key, err = strconv.ParseInt(raw, 10, 64)
					if err == nil {
						err = announcements.announcementService.MarkRead(ctx, user, key)
					}
				}
				if err != nil {
					response.ErrorFrom(c, err)
					return
				}
			}
			if err := h.store.AcknowledgeNotifications(ctx, user, ids, c.Request.Method == http.MethodDelete); err != nil {
				bridgeFailure(c, err)
				return
			}
			c.Status(http.StatusNoContent)
			return
		}
		sort.Slice(visible, func(i, j int) bool {
			if visible[i].Published.Equal(visible[j].Published) {
				return visible[i].ID > visible[j].ID
			}
			return visible[i].Published.After(visible[j].Published)
		})
		c.Header("Cache-Control", "private, no-store")
		response.Success(c, gin.H{"items": visible})
	}
}
