// Copyright 2025 Arcentra Authors.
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

package repo

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/arcentrix/arcentra/internal/control/consts"
	"github.com/arcentrix/arcentra/internal/control/model"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func readSetting(t *testing.T, db *gorm.DB, name string) map[string]any {
	t.Helper()
	var setting model.Setting
	if err := db.Where("name = ?", name).First(&setting).Error; err != nil {
		t.Fatalf("setting %s: %v", name, err)
	}
	value := map[string]any{}
	if err := json.Unmarshal(setting.Value, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestMigrateSchemaSeedsAgentSettingsOnce(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	defer sqlDB.Close()

	if err := MigrateSchema(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	secret := readSetting(t, db, consts.SettingNameAgentSecretKey)
	salt, _ := secret["salt"].(string)
	key, _ := secret["secret_key"].(string)
	if len(salt) != 32 || len(key) != 64 {
		t.Fatalf("agent secret must be random hex, got salt=%d key=%d chars", len(salt), len(key))
	}
	if approve := readSetting(t, db, consts.SettingNameAgentAutoApprove); approve["auto_approve"] != false {
		t.Fatalf("new agents must wait for approval by default, got %#v", approve)
	}

	if err := MigrateSchema(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	again := readSetting(t, db, consts.SettingNameAgentSecretKey)
	if again["salt"] != salt || again["secret_key"] != key {
		t.Fatal("re-running migration must not rotate the agent secret")
	}
}

func TestMigrateSchemaKeepsOperatorSettings(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	defer sqlDB.Close()

	if err := db.AutoMigrate(&model.Setting{}); err != nil {
		t.Fatal(err)
	}
	existing := []model.Setting{
		{Name: consts.SettingNameAgentSecretKey, Value: []byte(`{"salt":"operator-salt","secret_key":"operator-key"}`)},
		{Name: consts.SettingNameAgentAutoApprove, Value: []byte(`{"auto_approve":true}`)},
	}
	if err := db.Create(&existing).Error; err != nil {
		t.Fatal(err)
	}

	if err := MigrateSchema(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	if secret := readSetting(t, db, consts.SettingNameAgentSecretKey); secret["salt"] != "operator-salt" || secret["secret_key"] != "operator-key" {
		t.Fatalf("operator secret was overwritten: %#v", secret)
	}
	if approve := readSetting(t, db, consts.SettingNameAgentAutoApprove); approve["auto_approve"] != true {
		t.Fatalf("operator approval policy was overwritten: %#v", approve)
	}
	var count int64
	db.Model(&model.Setting{}).Count(&count)
	if count != 2 {
		t.Fatalf("expected 2 settings, got %d", count)
	}
}
