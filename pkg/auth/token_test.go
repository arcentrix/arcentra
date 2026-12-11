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

package auth

import (
	nethttp "net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/arcentrix/arcentra/pkg/http/jwt"
	"github.com/gofiber/fiber/v2"
)

func TestCurrentUserIDFallsBackToAccessTokenCookie(t *testing.T) {
	const secret = "test-secret"
	access, _, err := jwt.GenToken("user-1", []byte(secret), time.Hour, 2*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	app := fiber.New()
	app.Get("/", func(c *fiber.Ctx) error { return c.SendString(CurrentUserID(c, secret)) })

	header := httptest.NewRequest(nethttp.MethodGet, "/", nil)
	header.Header.Set("Authorization", "Bearer "+access)
	cookie := httptest.NewRequest(nethttp.MethodGet, "/", nil)
	cookie.AddCookie(&nethttp.Cookie{Name: AccessTokenCookie, Value: access})
	malformed := httptest.NewRequest(nethttp.MethodGet, "/", nil)
	malformed.Header.Set("Authorization", access)
	malformed.AddCookie(&nethttp.Cookie{Name: AccessTokenCookie, Value: access})

	for name, tc := range map[string]struct {
		req  *nethttp.Request
		want string
	}{"header": {header, "user-1"}, "cookie": {cookie, "user-1"}, "malformed header wins": {malformed, ""}} {
		resp, err := app.Test(tc.req)
		if err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 64)
		n, _ := resp.Body.Read(buf)
		if got := string(buf[:n]); got != tc.want {
			t.Fatalf("%s: got %q want %q", name, got, tc.want)
		}
	}
}
