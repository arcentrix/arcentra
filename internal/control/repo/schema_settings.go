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

// seedDefaultSettings 为新库写入 agent 注册依赖的系统设置，已存在的设置保持不变：
//   - AGENT_SECRET_KEY：签发 agent 令牌用的随机密钥，每个库独立生成，可通过设置接口轮换
//   - AGENT_AUTO_APPROVE：默认关闭，新注册的 agent 需要管理员审批
func seedDefaultSettings(ctx context.Context, db *gorm.DB) error {
	secret, err := newAgentSecretSetting()
	if err != nil {
		return err
	}
	autoApprove, err := json.Marshal(map[string]bool{"auto_approve": false})
	if err != nil {
		return err
	}
	seeds := []model.Setting{
		{Name: consts.SettingNameAgentSecretKey, Value: secret},
		{Name: consts.SettingNameAgentAutoApprove, Value: autoApprove},
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for i := range seeds {
			if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "name"}}, DoNothing: true}).Create(&seeds[i]).Error; err != nil {
				return fmt.Errorf("seed setting %s: %w", seeds[i].Name, err)
			}
		}
		return nil
	})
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
