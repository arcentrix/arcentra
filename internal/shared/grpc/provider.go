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

package grpc

import (
	"github.com/arcentrix/arcentra/internal/control/repo"
	"github.com/arcentrix/arcentra/internal/control/service"
	"github.com/arcentrix/arcentra/internal/shared/grpc/interceptor"
	"github.com/arcentrix/arcentra/pkg/cache"
	mqnats "github.com/arcentrix/arcentra/pkg/mq/nats"
	"github.com/google/wire"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// ProviderSet 提供 gRPC 服务层相关的依赖（主程序使用）
var ProviderSet = wire.NewSet(
	ProvideGrpcServer,
	ProvideGrpcClient,
)

// ProvideGrpcServer 提供 gRPC 服务器实例
func ProvideGrpcServer(
	cfg *Conf,
	services *service.Services,
	repos *repo.Repositories,
	c cache.ICache,
	mysqlDB *gorm.DB,
	natsCfg mqnats.Config,
) (*ServerWrapper, error) {
	server, err := NewGrpcServer(*cfg)
	if err != nil {
		return nil, err
	}

	// Set up token verifier for agent authentication
	tokenVerifier := interceptor.NewAgentTokenVerifier(services.Agent, repos.Agent, services.Setting, c)
	interceptor.SetTokenVerifier(tokenVerifier)
	interceptor.SetAuthorizer(services.Authorizer)

	// 获取 Redis 客户端
	var redisClient *redis.Client
	// 使用类型断言获取 RedisCache，然后调用 GetClient()
	if rc, ok := c.(interface{ GetClient() *redis.Client }); ok {
		redisClient = rc.GetClient()
	}

	server.Register(services, redisClient, mysqlDB, natsCfg)
	return server, nil
}

// ProvideGrpcClient 提供 gRPC 客户端实例
func ProvideGrpcClient(cfg *ClientConf) (*ClientWrapper, error) {
	return NewGrpcClient(*cfg)
}
