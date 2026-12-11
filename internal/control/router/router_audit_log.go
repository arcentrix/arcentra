// Copyright 2026 Arcentra Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package router

import (
	"time"

	"github.com/arcentrix/arcentra/internal/control/model"
	"github.com/arcentrix/arcentra/pkg/http"
	"github.com/arcentrix/arcentra/pkg/http/middleware"
	"github.com/gofiber/fiber/v2"
)

func (rt *Router) auditLogRouter(r fiber.Router, authMiddleware fiber.Handler, subjectMiddleware fiber.Handler) {
	g := r.Group("/audit-logs")
	{
		g.Get("/", authMiddleware, subjectMiddleware, rt.permission("audit:read", middleware.ResolvePlatformScope()), rt.listAuditLogs)
	}
}

func (rt *Router) listAuditLogs(c *fiber.Ctx) error {
	pageNum := rt.HTTP.QueryInt(c, "pageNum")
	pageSize := rt.HTTP.QueryInt(c, "pageSize")
	action := c.Query("action")
	actorUserID := c.Query("actorUserId")

	if pageNum <= 0 {
		pageNum = 1
	}
	if pageSize <= 0 {
		pageSize = 20
	}
	list, total, err := rt.Services.AuditLog.List(c.Context(), action, actorUserID, pageNum, pageSize)
	if err != nil {
		return http.Err(c, http.Failed.Code, err.Error())
	}
	return http.Detail(c, map[string]any{
		"list":     rt.auditLogViews(list),
		"total":    total,
		"pageNum":  pageNum,
		"pageSize": pageSize,
	})
}

// auditLogView 在审计记录上补充发生时间和操作人用户名，供前端审计页展示
type auditLogView struct {
	model.AuditLog
	ActorUsername string    `json:"actorUsername"`
	CreatedAt     time.Time `json:"createdAt"`
}

func (rt *Router) auditLogViews(list []model.AuditLog) []auditLogView {
	names := map[string]string{}
	views := make([]auditLogView, 0, len(list))
	for _, entry := range list {
		name, seen := names[entry.ActorUserID]
		if !seen && entry.ActorUserID != "" && rt.Services != nil && rt.Services.User != nil {
			if info, err := rt.Services.User.FetchUserInfo(entry.ActorUserID); err == nil && info != nil {
				name = info.Username
			}
			names[entry.ActorUserID] = name
		}
		views = append(views, auditLogView{AuditLog: entry, ActorUsername: name, CreatedAt: entry.CreatedAt})
	}
	return views
}
