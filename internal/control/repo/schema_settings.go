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
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/arcentrix/arcentra/internal/control/consts"
	"github.com/arcentrix/arcentra/internal/control/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// seedDefaultSettings 为新库写入明确的 agent 审批策略（默认关闭自动审批），已有值不覆盖。
// 签名密钥不在迁移时生成：首次构建引导要求管理员显式配置，见 EnsureAgentSigningKey。
func seedDefaultSettings(ctx context.Context, db *gorm.DB) error {
	autoApprove, err := json.Marshal(map[string]bool{"auto_approve": false})
	if err != nil {
		return err
	}
	_, err = createSettingIfAbsent(ctx, db, consts.SettingNameAgentAutoApprove, autoApprove)
	return err
}

// EnsureAgentSigningKey 在尚未配置时生成随机的 agent 签名密钥（AGENT_SECRET_KEY），
// 已有密钥保持不变。返回是否新生成。
func EnsureAgentSigningKey(ctx context.Context, db *gorm.DB) (bool, error) {
	if db == nil {
		return false, fmt.Errorf("database is required")
	}
	secret, err := newAgentSecretSetting()
	if err != nil {
		return false, err
	}
	return createSettingIfAbsent(ctx, db, consts.SettingNameAgentSecretKey, secret)
}

func createSettingIfAbsent(ctx context.Context, db *gorm.DB, name string, value []byte) (bool, error) {
	setting := model.Setting{Name: name, Value: value}
	result := db.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "name"}}, DoNothing: true}).Create(&setting)
	if result.Error != nil {
		return false, fmt.Errorf("seed setting %s: %w", name, result.Error)
	}
	return result.RowsAffected > 0, nil
}

func newAgentSecretSetting() ([]byte, error) {
	salt, err := randomHex(16)
	if err != nil {
		return nil, err
	}
	key, err := randomHex(32)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]string{"salt": salt, "secret_key": key})
}

func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate agent secret: %w", err)
	}
	return hex.EncodeToString(buf), nil
}
