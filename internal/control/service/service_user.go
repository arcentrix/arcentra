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

package service

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/arcentrix/arcentra/internal/control/consts"
	"github.com/arcentrix/arcentra/internal/control/model"
	"github.com/arcentrix/arcentra/internal/control/repo"
	"github.com/arcentrix/arcentra/pkg/cache"
	"github.com/arcentrix/arcentra/pkg/http"
	"github.com/arcentrix/arcentra/pkg/http/jwt"
	"github.com/arcentrix/arcentra/pkg/id"
	"github.com/arcentrix/arcentra/pkg/log"
	"github.com/arcentrix/arcentra/pkg/safe"
	"github.com/arcentrix/arcentra/pkg/util"
	"github.com/bytedance/sonic"
	"golang.org/x/crypto/bcrypt"
)

type LoginService interface {
	Login(login *model.Login, auth http.Auth) (*model.LoginResp, error)
}

type UserService struct {
	cache          cache.ICache
	userRepo       repo.IUserRepository
	userExtRepo    repo.IUserExtRepository
	roleGrantRepo  repo.IRoleGrantRepository
	permissionRepo repo.IPermissionRepository
	menuRepo       repo.IMenuRepository
	roleRepo       repo.IRoleRepository
	menuService    *MenuService
}

func NewUserService(
	cacheStore cache.ICache,
	userRepo repo.IUserRepository,
	userExtRepo repo.IUserExtRepository,
	roleGrantRepo repo.IRoleGrantRepository,
	permissionRepo repo.IPermissionRepository,
	menuRepo repo.IMenuRepository,
	roleRepo repo.IRoleRepository,
	menuService *MenuService,
) *UserService {
	return &UserService{
		cache:          cacheStore,
		userRepo:       userRepo,
		userExtRepo:    userExtRepo,
		roleGrantRepo:  roleGrantRepo,
		permissionRepo: permissionRepo,
		menuRepo:       menuRepo,
		roleRepo:       roleRepo,
		menuService:    menuService,
	}
}

func (ul *UserService) Login(login *model.Login, auth http.Auth) (*model.LoginResp, error) {
	invalidCredentials := errors.New("Invalid credentials")
	if login == nil || (login.Username == "" && login.Email == "") {
		return nil, invalidCredentials
	}
	userInfo, err := ul.userRepo.Login(login)
	if err != nil {
		log.Error("login rejected")
		return nil, invalidCredentials
	}
	if userInfo == nil || userInfo.Username == "" {
		log.Error("login rejected")
		return nil, invalidCredentials
	}
	// 验证用户名或邮箱匹配（允许使用邮箱登录，或 OAuth 登录时密码为空）
	if login.Username != "" && userInfo.Username != login.Username {
		log.Error("login rejected")
		return nil, invalidCredentials
	}

	// 如果提供了密码，则进行密码验证（用于普通登录）
	// 如果密码为空，则跳过密码验证（用于 OAuth 登录）
	if login.Password != "" {
		pwd, decodeErr := base64.StdEncoding.DecodeString(login.Password)
		if decodeErr != nil {
			log.Error("login rejected")
			return nil, invalidCredentials
		}

		// compare stored password hash with provided password
		if !comparePassword(userInfo.Password, string(pwd)) {
			log.Error("login rejected")
			return nil, invalidCredentials
		}
	}

	aToken, rToken, err := jwt.GenToken(userInfo.UserID, []byte(auth.SecretKey), auth.AccessExpire, auth.RefreshExpire)
	if err != nil {
		log.Errorw("failed to generate tokens", "userID", userInfo.UserID, "error", err)
		return nil, err
	}

	now := time.Now()
	createAt := now.Unix()
	expireAt := now.Add(auth.AccessExpire).Unix()

	// 获取用户的角色信息和路由信息
	roles, routes, err := ul.GetUserRolesAndRoutes(userInfo.UserID, "")
	if err != nil {
		log.Warnw("failed to get user roles and routes", "userID", userInfo.UserID, "error", err)
		// 如果获取失败，返回空数组，不影响登录流程
		roles = []model.RoleDTO{}
		routes = []string{}
	}

	resp := &model.LoginResp{
		UserInfo: model.UserInfo{
			UserID:   userInfo.UserID,
			Username: userInfo.Username,
			FullName: userInfo.FullName,
			Avatar:   userInfo.Avatar,
			Email:    userInfo.Email,
			Phone:    userInfo.Phone,
		},
		Token: map[string]string{
			"accessToken":  aToken,
			"refreshToken": rToken,
			"expireAt":     fmt.Sprintf("%d", expireAt),
			"createAt":     fmt.Sprintf("%d", createAt),
		},
		Role:     roles,
		Routes:   routes,
		ExpireAt: expireAt,
		CreateAt: createAt,
	}

	// Persist token/user cache synchronously.
	// Authorization middleware depends on Redis token info; making this async can cause
	// "token expired" responses immediately after login due to race conditions.
	if err = ul.userRepo.SetLoginRespInfo(auth, resp); err != nil {
		log.Errorw("failed to set login response info", "userID", userInfo.UserID, "error", err)
		return nil, err
	}

	// update last login time in userInfo ext (non-critical, async)
	safe.Go(func() {
		if ul.userExtRepo != nil {
			if err := ul.userExtRepo.UpdateLastLogin(context.Background(), userInfo.UserID); err != nil {
				log.Warnw("failed to update last login time", "userID", userInfo.UserID, "error", err)
			}
		}
	})

	return resp, nil
}

func (ul *UserService) Refresh(userID, rToken string, auth *http.Auth) (map[string]string, error) {
	if userID == "" || rToken == "" {
		return nil, errors.New(http.InvalidToken.Msg)
	}
	// 只接受该用户当前保存的 refresh_token，登出或轮换后旧令牌失效
	stored, err := ul.userRepo.GetToken(consts.UserRefreshTokenKey + userID)
	if err != nil {
		return nil, errors.New(http.InvalidToken.Msg)
	}
	var info http.TokenInfo
	if decodeErr := sonic.UnmarshalString(stored, &info); decodeErr != nil || info.RefreshToken != rToken {
		return nil, errors.New(http.InvalidToken.Msg)
	}

	token, err := jwt.RefreshToken(auth, userID, rToken)
	if err != nil {
		log.Errorw("failed to refresh token", "userID", userID, "error", err)
		return nil, err
	}

	// calculate token expiration time
	expireAt := time.Now().Add(auth.AccessExpire).Unix()
	token["expireAt"] = fmt.Sprintf("%d", expireAt)

	_, err = ul.userRepo.SetToken(userID, token["accessToken"], *auth)
	if err != nil {
		log.Errorw("failed to set token in Redis", "userID", userID, "error", err)
		return token, err
	}

	if _, err := ul.userRepo.SetRefreshToken(userID, token["refreshToken"], *auth); err != nil {
		log.Errorw("failed to set refresh token in Redis", "userID", userID, "error", err)
		return token, err
	}

	return token, nil
}

func (ul *UserService) Register(register *model.Register) error {
	if register == nil || register.Username == "" || register.Password == "" {
		return errors.New("username and password are required")
	}
	// 注册与登录共用 base64 传输约定，只对解码后的密码生成哈希
	decoded, err := base64.StdEncoding.Strict().DecodeString(register.Password)
	if err != nil || len(decoded) == 0 {
		return errors.New("invalid password format")
	}
	password, err := getPassword(string(decoded))
	if err != nil {
		return err
	}
	register.UserID = id.GetUUIDWithoutDashes()
	// set default values if not provided
	if register.FullName == "" {
		register.FullName = register.Username
	}
	register.CreatedAt = time.Now()
	register.Password = string(password)
	if err = ul.userRepo.Register(register); err != nil {
		return err
	}

	// 创建 UserExt 记录（替代数据库触发器）
	err = ul.createUserExtIfNotExists(context.Background(), register.UserID)
	if err != nil {
		log.Errorw("failed to create user ext after registration", "username", register.Username, "userID", register.UserID, "error", err)
		// 不返回错误，因为用户已经创建成功，UserExt 可以在后续操作中创建
	}

	return nil
}

func (ul *UserService) Logout(userID string) error {
	// delete token
	tokenKey := consts.UserTokenKey + userID
	if err := ul.userRepo.DelToken(tokenKey); err != nil {
		log.Errorw("failed to delete token", "userID", userID, "error", err)
		return errors.New(http.TokenBeEmpty.Msg)
	}

	refreshTokenKey := consts.UserRefreshTokenKey + userID
	if err := ul.userRepo.DelToken(refreshTokenKey); err != nil {
		log.Errorw("failed to delete refresh token", "userID", userID, "error", err)
	}

	// delete user info cache
	userInfoKey := consts.UserInfoKey + userID
	if err := ul.userRepo.DelToken(userInfoKey); err != nil {
		log.Errorw("failed to delete user info", "userID", userID, "error", err)
		// user info deletion failure does not affect logout
	}

	return nil
}

// createUserExtIfNotExists creates UserExt record if it doesn't exist
func (ul *UserService) createUserExtIfNotExists(ctx context.Context, userID string) error {
	exists, err := ul.userExtRepo.Exists(ctx, userID)
	if err != nil {
		return fmt.Errorf("failed to check user ext exists: %w", err)
	}
	if exists {
		return nil
	}

	now := time.Now()
	userExt := &model.UserExt{
		UserID:           userID,
		Timezone:         "UTC",
		InvitationStatus: model.UserInvitationStatusAccepted,
	}
	userExt.CreatedAt = now
	userExt.UpdatedAt = now

	if err := ul.userExtRepo.Create(ctx, userExt); err != nil {
		return fmt.Errorf("failed to create user ext: %w", err)
	}

	return nil
}

func (ul *UserService) AddUser(ctx context.Context, addUserReq model.AddUserReq) error {
	var err error
	addUserReq.UserID = id.GetUUIDWithoutDashes()
	addUserReq.IsEnabled = 1
	addUserReq.CreatedAt = time.Now()
	if err = ul.userRepo.AddUser(&addUserReq); err != nil {
		return err
	}

	err = ul.createUserExtIfNotExists(ctx, addUserReq.UserID)
	if err != nil {
		log.Errorw("failed to create user ext after adding user", "username", addUserReq.Username, "userID", addUserReq.UserID, "error", err)
		// 不返回错误，因为用户已经创建成功，UserExt 可以在后续操作中创建
	}

	return nil
}

// InviteUser 邀请用户：根据 email 创建用户并按需授予角色（platform 作用域）
func (ul *UserService) InviteUser(ctx context.Context, email, roleID, invitedBy string) (string, error) {
	if email == "" {
		return "", errors.New("email is required")
	}
	username := emailToUsername(email)
	tempPassword, err := getPassword(id.GetUUIDWithoutDashes())
	if err != nil {
		return "", fmt.Errorf("hash temp password: %w", err)
	}
	addReq := model.AddUserReq{
		UserID:    id.GetUUIDWithoutDashes(),
		Username:  username,
		FullName:  username,
		Email:     email,
		Password:  string(tempPassword),
		IsEnabled: 1,
		CreatedAt: time.Now(),
	}
	if err := ul.userRepo.AddUser(&addReq); err != nil {
		return "", fmt.Errorf("add user: %w", err)
	}
	if err := ul.createUserExtIfNotExists(ctx, addReq.UserID); err != nil {
		log.Warnw("failed to init user ext after invite", "userID", addReq.UserID, "error", err)
	}
	if roleID != "" {
		grant := &model.RoleGrant{
			GrantID:     id.GetUUIDWithoutDashes(),
			SubjectType: string(consts.SubjectTypeUser),
			SubjectID:   addReq.UserID,
			RoleID:      roleID,
			ScopeType:   string(consts.ScopeTypePlatform),
			ScopeID:     "",
			GrantedBy:   invitedBy,
			IsEnabled:   1,
		}
		if err := ul.roleGrantRepo.Create(ctx, grant); err != nil {
			log.Errorw("failed to grant invited user role", "userID", addReq.UserID, "roleID", roleID, "error", err)
		}
	}
	return addReq.UserID, nil
}

// emailToUsername 从 email 生成默认用户名
func emailToUsername(email string) string {
	for i := 0; i < len(email); i++ {
		if email[i] == '@' {
			if i == 0 {
				return email
			}
			return email[:i]
		}
	}
	return email
}

func (ul *UserService) UpdateUser(userID string, updateReq *model.UpdateUserReq) error {
	// Check if user exists
	_, err := ul.userRepo.GetUserByUserID(userID)
	if err != nil {
		log.Errorw("get user by userID failed", "userID", userID, "error", err)
		return err
	}

	// Build and update User fields
	updates := buildUserUpdateMap(updateReq)
	if len(updates) > 0 {
		updates["updated_at"] = time.Now()
		if err := ul.userRepo.UpdateUser(userID, updates); err != nil {
			log.Errorw("update user failed", "userID", userID, "error", err)
			return err
		}
	}

	// clear user info cache after update
	userInfoKey := consts.UserInfoKey + userID
	if err := ul.userRepo.DelToken(userInfoKey); err != nil {
		log.Warnw("failed to clear user info cache", "userID", userID, "error", err)
	}

	return nil
}

// buildUserUpdateMap builds update map for User fields
func buildUserUpdateMap(req *model.UpdateUserReq) map[string]any {
	updates := make(map[string]any)
	util.SetIfNotNil(updates, "full_name", req.FullName)
	util.SetIfNotNil(updates, "avatar", req.Avatar)
	util.SetIfNotNil(updates, "email", req.Email)
	util.SetIfNotNil(updates, "phone", req.Phone)
	util.SetIfNotNil(updates, "is_enabled", req.IsEnabled)
	return updates
}

func (ul *UserService) FetchUserInfo(userID string) (*model.UserInfo, error) {
	userInfo, err := ul.userRepo.FetchUserInfo(userID)
	if err != nil {
		return nil, err
	}

	return userInfo, err
}

func (ul *UserService) GetUserList(pageNum, pageSize int) ([]repo.UserWithExt, int64, error) {
	// set default values
	if pageNum <= 0 {
		pageNum = 1
	}
	if pageSize <= 0 {
		pageSize = 10
	}

	offset := (pageNum - 1) * pageSize
	users, count, err := ul.userRepo.GetUserList(offset, pageSize)
	if err != nil {
		return nil, 0, err
	}

	return users, count, err
}

func (ul *UserService) GetUsersByRole(roleID, roleName string, pageNum, pageSize int) ([]repo.UserWithExt, int64, error) {
	// set default values
	if pageNum <= 0 {
		pageNum = 1
	}
	if pageSize <= 0 {
		pageSize = 10
	}

	offset := (pageNum - 1) * pageSize
	users, count, err := ul.userRepo.GetUsersByRole(roleID, roleName, offset, pageSize)
	if err != nil {
		log.Errorw("get users by role failed", "roleID", roleID, "roleName", roleName, "error", err)
		return nil, 0, err
	}

	return users, count, err
}

func comparePassword(oldPassword, newPassword string) bool {
	err := bcrypt.CompareHashAndPassword([]byte(oldPassword), []byte(newPassword))
	return err == nil
}

// ResetPassword resets user password (for forgot password scenario, no old password required)
func (ul *UserService) ResetPassword(userID string, req *model.ResetPasswordReq) error {
	// decode new password from base64
	newPwd, err := base64.StdEncoding.DecodeString(req.NewPassword)
	if err != nil {
		log.Errorw("failed to decode new password", "userID", userID, "error", err)
		return errors.New("invalid new password format")
	}

	// validate new password length
	if len(newPwd) < 6 {
		return errors.New("new password must be at least 6 characters")
	}

	// hash new password
	newPasswordHash, err := getPassword(string(newPwd))
	if err != nil {
		log.Errorw("failed to hash new password", "userID", userID, "error", err)
		return errors.New("failed to process new password")
	}

	// update password
	if err := ul.userRepo.ResetPassword(userID, string(newPasswordHash)); err != nil {
		log.Errorw("failed to reset password", "userID", userID, "error", err)
		return errors.New("failed to reset password")
	}

	// invalidate all tokens for security
	tokenKey := consts.UserTokenKey + userID
	if err := ul.userRepo.DelToken(tokenKey); err != nil {
		log.Warnw("failed to delete token after password reset", "userID", userID, "error", err)
		// this is not critical, continue
	}

	refreshTokenKey := consts.UserRefreshTokenKey + userID
	if err := ul.userRepo.DelToken(refreshTokenKey); err != nil {
		log.Warnw("failed to delete refresh token after password reset", "userID", userID, "error", err)
	}

	log.Infow("user password reset successfully", "userID", userID)
	return nil
}

// UpdateAvatar updates user avatar URL and clears cache
func (ul *UserService) UpdateAvatar(userID, avatarURL string) error {
	// update avatar in database
	if err := ul.userRepo.UpdateAvatar(userID, avatarURL); err != nil {
		log.Errorw("failed to update user avatar", "userID", userID, "error", err)
		return errors.New("failed to update user avatar")
	}

	// clear user info cache in Redis
	if ul.cache != nil {
		key := consts.UserInfoKey + userID
		if err := ul.cache.Del(context.Background(), key).Err(); err != nil {
			log.Warnw("failed to clear user info cache", "userID", userID, "error", err)
			// not critical, continue
		}
	}

	log.Infow("user avatar updated successfully", "userID", userID, "avatarURL", avatarURL)
	return nil
}

// listUserRoleIDs 返回用户当前生效的角色ID列表（已去重）
func (ul *UserService) listUserRoleIDs(ctx context.Context, userID string) ([]string, error) {
	grants, err := ul.roleGrantRepo.ListBySubject(ctx, string(consts.SubjectTypeUser), userID)
	if err != nil {
		log.Errorw("failed to list user role grants", "userID", userID, "error", err)
		return nil, err
	}
	if len(grants) == 0 {
		return []string{}, nil
	}
	seen := make(map[string]struct{}, len(grants))
	roleIDs := make([]string, 0, len(grants))
	for _, grant := range grants {
		if grant.RoleID == "" {
			continue
		}
		if _, ok := seen[grant.RoleID]; ok {
			continue
		}
		seen[grant.RoleID] = struct{}{}
		roleIDs = append(roleIDs, grant.RoleID)
	}
	return roleIDs, nil
}

// GetUserRoles 获取用户的角色信息
func (ul *UserService) GetUserRoles(ctx context.Context, userID string) ([]model.RoleDTO, error) {
	roleIDs, err := ul.listUserRoleIDs(ctx, userID)
	if err != nil {
		return nil, err
	}
	if len(roleIDs) == 0 {
		return []model.RoleDTO{}, nil
	}
	roles, err := ul.roleRepo.BatchGet(ctx, roleIDs)
	if err != nil {
		log.Errorw("failed to get roles", "roleIDs", roleIDs, "error", err)
		return nil, err
	}
	roleList := make([]model.RoleDTO, 0, len(roles))
	for _, role := range roles {
		roleList = append(roleList, model.RoleDTO{
			RoleID:      role.RoleID,
			Name:        role.Name,
			DisplayName: role.DisplayName,
			Description: role.Description,
		})
	}
	return roleList, nil
}

// listAllowedMenusByRoles 根据角色集合返回可访问的菜单（处理通配权限）
func (ul *UserService) listAllowedMenusByRoles(ctx context.Context, roleIDs []string) ([]model.Menu, error) {
	allMenus, err := ul.menuRepo.List(ctx)
	if err != nil {
		log.Errorw("failed to list menus", "error", err)
		return nil, err
	}
	if len(roleIDs) == 0 {
		return []model.Menu{}, nil
	}

	bindings, err := ul.permissionRepo.ListRoleBindings(ctx, roleIDs)
	if err != nil {
		log.Errorw("failed to list role permission bindings", "roleIDs", roleIDs, "error", err)
		return nil, err
	}
	if len(bindings) == 0 {
		return []model.Menu{}, nil
	}

	permissionIDSet := make(map[string]struct{}, len(bindings))
	permissionIDs := make([]string, 0, len(bindings))
	for _, binding := range bindings {
		if binding.PermissionID == "" {
			continue
		}
		if _, ok := permissionIDSet[binding.PermissionID]; ok {
			continue
		}
		permissionIDSet[binding.PermissionID] = struct{}{}
		permissionIDs = append(permissionIDs, binding.PermissionID)
	}
	permissions, err := ul.permissionRepo.GetByPermissionIDs(ctx, permissionIDs)
	if err != nil {
		log.Errorw("failed to get permissions", "permissionIDs", permissionIDs, "error", err)
		return nil, err
	}

	hasWildcard := false
	for _, permission := range permissions {
		if permission.ResourceType == "*" && permission.Action == "*" {
			hasWildcard = true
			break
		}
	}

	allowed := make([]model.Menu, 0, len(allMenus))
	for _, menu := range allMenus {
		if menu.IsEnabled != model.MenuEnabled {
			continue
		}
		if menu.PermissionID == "" || hasWildcard {
			allowed = append(allowed, menu)
			continue
		}
		if _, ok := permissionIDSet[menu.PermissionID]; ok {
			allowed = append(allowed, menu)
		}
	}
	return allowed, nil
}

// GetUserRoutes 获取用户可访问的路由列表
func (ul *UserService) GetUserRoutes(ctx context.Context, userID string, _ string) ([]string, error) {
	roleIDs, err := ul.listUserRoleIDs(ctx, userID)
	if err != nil {
		return nil, err
	}
	if len(roleIDs) == 0 {
		return []string{}, nil
	}
	menus, err := ul.listAllowedMenusByRoles(ctx, roleIDs)
	if err != nil {
		return nil, err
	}
	routes := make([]string, 0, len(menus))
	for _, menu := range menus {
		if menu.Path != "" {
			routes = append(routes, menu.Path)
		}
	}
	return routes, nil
}

// GetUserMenus 获取用户可访问的菜单列表（树形结构）
func (ul *UserService) GetUserMenus(ctx context.Context, userID string, _ string) ([]model.MenuDTO, []string, error) {
	roleIDs, err := ul.listUserRoleIDs(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	if len(roleIDs) == 0 {
		return []model.MenuDTO{}, []string{}, nil
	}
	menus, err := ul.listAllowedMenusByRoles(ctx, roleIDs)
	if err != nil {
		return nil, nil, err
	}
	menuTree := ul.menuService.BuildMenuTree(menus)
	routes := ul.menuService.ExtractRoutes(menuTree)
	return menuTree, routes, nil
}

type userRolesRoutesCache struct {
	Roles  []model.RoleDTO `json:"roles"`
	Routes []string        `json:"routes"`
}

// GetUserRolesAndRoutes 获取用户的角色信息和路由信息
func (ul *UserService) GetUserRolesAndRoutes(userID string, resourceID string) ([]model.RoleDTO, []string, error) {
	ctx := context.Background()

	keyFunc := func(params ...any) string {
		userID := params[0].(string)
		resID := params[1].(string)
		if resID == "" {
			resID = "default"
		}
		return consts.UserRolesRoutesKey + userID + ":" + resID
	}

	queryFunc := func(ctx context.Context) (userRolesRoutesCache, error) {
		roleIDs, err := ul.listUserRoleIDs(ctx, userID)
		if err != nil {
			return userRolesRoutesCache{}, err
		}
		if len(roleIDs) == 0 {
			return userRolesRoutesCache{Roles: []model.RoleDTO{}, Routes: []string{}}, nil
		}
		roles, err := ul.roleRepo.BatchGet(ctx, roleIDs)
		if err != nil {
			log.Errorw("failed to get roles", "roleIDs", roleIDs, "error", err)
			return userRolesRoutesCache{}, err
		}
		roleList := make([]model.RoleDTO, 0, len(roles))
		for _, role := range roles {
			roleList = append(roleList, model.RoleDTO{
				RoleID:      role.RoleID,
				Name:        role.Name,
				DisplayName: role.DisplayName,
				Description: role.Description,
			})
		}
		menus, err := ul.listAllowedMenusByRoles(ctx, roleIDs)
		if err != nil {
			return userRolesRoutesCache{}, err
		}
		routes := make([]string, 0, len(menus))
		for _, menu := range menus {
			if menu.Path != "" {
				routes = append(routes, menu.Path)
			}
		}
		return userRolesRoutesCache{Roles: roleList, Routes: routes}, nil
	}

	cq := cache.NewCachedQuery(
		ul.cache,
		keyFunc,
		queryFunc,
		cache.WithTTL[userRolesRoutesCache](10*time.Minute),
		cache.WithLogPrefix[userRolesRoutesCache]("[UserService]"),
	)

	data, err := cq.Get(ctx, userID, resourceID)
	if err != nil {
		return nil, nil, err
	}

	return data.Roles, data.Routes, nil
}
