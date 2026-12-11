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
	"sort"

	"github.com/arcentrix/arcentra/pkg/http"
	"github.com/arcentrix/arcentra/pkg/plugin"
	"github.com/gofiber/fiber/v2"
)

// PluginLister 返回已注册插件的元信息，由插件管理器实现
type PluginLister interface {
	ListPlugins() map[string]*plugin.Info
}

// pluginView 是插件列表接口返回给前端的结构
type pluginView struct {
	ID          int    `json:"id"`
	PluginID    string `json:"pluginId"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
	Author      string `json:"author,omitempty"`
	PluginType  string `json:"pluginType"`
	Repository  string `json:"repository,omitempty"`
}

var pluginTypeNames = map[plugin.Type]string{
	plugin.TypeSource:      "source",
	plugin.TypeBuild:       "build",
	plugin.TypeTest:        "test",
	plugin.TypeDeploy:      "deploy",
	plugin.TypeSecurity:    "security",
	plugin.TypeNotify:      "notify",
	plugin.TypeApproval:    "approval",
	plugin.TypeStorage:     "storage",
	plugin.TypeAnalytics:   "analytics",
	plugin.TypeIntegration: "integration",
	plugin.TypeCustom:      "custom",
}

func pluginTypeName(t plugin.Type) string {
	if name, ok := pluginTypeNames[t]; ok {
		return name
	}
	return "custom"
}

func (rt *Router) pluginRouter(r fiber.Router, authMW fiber.Handler) {
	group := r.Group("/plugins", authMW)
	group.Get("/", rt.listPlugins)
	group.Get("/:pluginId", rt.listPluginVersions)
	group.Get("/:pluginId/versions/:version", rt.getPluginVersion)
}

// registeredPlugins 返回按名称排序的插件视图，pluginId 非空时只保留该插件
func (rt *Router) registeredPlugins(pluginID string) []pluginView {
	views := make([]pluginView, 0)
	if rt.Plugins == nil {
		return views
	}
	for name, info := range rt.Plugins.ListPlugins() {
		if info == nil || (pluginID != "" && name != pluginID) {
			continue
		}
		views = append(views, pluginView{
			PluginID:    name,
			Name:        info.Name,
			Version:     info.Version,
			Description: info.Description,
			Author:      info.Author,
			PluginType:  pluginTypeName(info.Type),
			Repository:  info.Homepage,
		})
	}
	sort.Slice(views, func(i, j int) bool { return views[i].PluginID < views[j].PluginID })
	for i := range views {
		views[i].ID = i + 1
	}
	return views
}

func (rt *Router) listPlugins(c *fiber.Ctx) error {
	plugins := rt.registeredPlugins(c.Query("pluginId"))
	return http.Detail(c, fiber.Map{"plugins": plugins, "count": len(plugins)})
}

func (rt *Router) listPluginVersions(c *fiber.Ctx) error {
	pluginID := c.Params("pluginId")
	versions := rt.registeredPlugins(pluginID)
	if len(versions) == 0 {
		return http.Err(c.Status(fiber.StatusNotFound), fiber.StatusNotFound, "plugin not found")
	}
	return http.Detail(c, fiber.Map{"pluginId": pluginID, "versions": versions, "count": len(versions)})
}

func (rt *Router) getPluginVersion(c *fiber.Ctx) error {
	for _, view := range rt.registeredPlugins(c.Params("pluginId")) {
		if view.Version == c.Params("version") {
			return http.Detail(c, view)
		}
	}
	return http.Err(c.Status(fiber.StatusNotFound), fiber.StatusNotFound, "plugin version not found")
}
