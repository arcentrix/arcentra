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

package jwt

import (
	"testing"
	"time"
)

func TestRefreshTokenCarriesSubject(t *testing.T) {
	secret := "test-secret"
	_, rToken, err := GenToken("user-1", []byte(secret), time.Minute, time.Hour)
	if err != nil {
		t.Fatalf("GenToken: %v", err)
	}
	subject, err := RefreshTokenSubject(rToken, secret)
	if err != nil {
		t.Fatalf("RefreshTokenSubject: %v", err)
	}
	if subject != "user-1" {
		t.Fatalf("subject = %q, want user-1", subject)
	}
	_, second, err := GenToken("user-1", []byte(secret), time.Minute, time.Hour)
	if err != nil {
		t.Fatalf("GenToken: %v", err)
	}
	if second == rToken {
		t.Fatal("refresh tokens issued in the same second must differ")
	}
	if _, err := RefreshTokenSubject(rToken, "other-secret"); err == nil {
		t.Fatal("expected error for wrong secret")
	}
	if _, err := RefreshTokenSubject("not-a-token", secret); err == nil {
		t.Fatal("expected error for malformed token")
	}
}
