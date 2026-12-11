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

	"github.com/gofiber/fiber/v2"
)

func TestRefreshTokenFromRequestSources(t *testing.T) {
	app := fiber.New()
	app.Post("/refresh", func(c *fiber.Ctx) error { return c.SendString(refreshTokenFromRequest(c)) })
	cases := []struct {
		name string
		req  func() *nethttp.Request
		want string
	}{
		{"query", func() *nethttp.Request {
			return httptest.NewRequest(nethttp.MethodPost, "/refresh?refreshToken=q", nil)
		}, "q"},
		{"json body", func() *nethttp.Request {
			r := httptest.NewRequest(nethttp.MethodPost, "/refresh", strings.NewReader(`{"refreshToken":"b"}`))
			r.Header.Set("Content-Type", "application/json")
			return r
		}, "b"},
		{"cookie", func() *nethttp.Request {
			r := httptest.NewRequest(nethttp.MethodPost, "/refresh", strings.NewReader(`{}`))
			r.Header.Set("Content-Type", "application/json")
			r.AddCookie(&nethttp.Cookie{Name: "refreshToken", Value: "c"})
			return r
		}, "c"},
		{"missing", func() *nethttp.Request {
			return httptest.NewRequest(nethttp.MethodPost, "/refresh", nil)
		}, ""},
	}
	for _, tc := range cases {
		resp, err := app.Test(tc.req())
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		if string(body) != tc.want {
			t.Fatalf("%s: got %q want %q", tc.name, body, tc.want)
		}
	}
}
