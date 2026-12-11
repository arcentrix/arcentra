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
	"io"
	nethttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/arcentrix/arcentra/pkg/http/middleware"
	"github.com/arcentrix/arcentra/pkg/plugin"
	"github.com/gofiber/fiber/v2"
)

type stubPluginLister map[string]*plugin.Info

func (s stubPluginLister) ListPlugins() map[string]*plugin.Info { return s }

func newPluginTestApp(lister PluginLister) *fiber.App {
	rt := &Router{Plugins: lister}
	app := fiber.New()
	app.Use(middleware.UnifiedResponseMiddleware())
	rt.pluginRouter(app, func(c *fiber.Ctx) error { return c.Next() })
	return app
}

func pluginRequest(t *testing.T, app *fiber.App, path string) (int, string) {
	t.Helper()
	resp, err := app.Test(httptest.NewRequest(nethttp.MethodGet, path, nil))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestPluginRoutesListRegisteredPlugins(t *testing.T) {
	app := newPluginTestApp(stubPluginLister{
		"git": {Name: "git", Version: "1.0.0", Type: plugin.TypeSource, Description: "Git source"},
		"svn": {Name: "svn", Version: "0.1.0", Type: plugin.TypeSource},
	})
	status, body := pluginRequest(t, app, "/plugins")
	if status != 200 || !strings.Contains(body, `"count":2`) ||
		!strings.Contains(body, `"pluginId":"git"`) || !strings.Contains(body, `"pluginType":"source"`) {
		t.Fatalf("unexpected list response %d %s", status, body)
	}
	status, body = pluginRequest(t, app, "/plugins/git/versions/1.0.0")
	if status != 200 || !strings.Contains(body, `"version":"1.0.0"`) {
		t.Fatalf("unexpected version response %d %s", status, body)
	}
	if status, _ = pluginRequest(t, app, "/plugins/missing"); status != 404 {
		t.Fatalf("missing plugin returned %d", status)
	}
}

func TestPluginRoutesWithoutManagerReturnEmptyList(t *testing.T) {
	status, body := pluginRequest(t, newPluginTestApp(nil), "/plugins")
	if status != 200 || !strings.Contains(body, `"plugins":[]`) {
		t.Fatalf("unexpected empty response %d %s", status, body)
	}
}
