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

package router

import (
	"strings"
	"time"

	"github.com/arcentrix/arcentra/internal/control/consts"
	"github.com/arcentrix/arcentra/internal/control/model"
	"github.com/arcentrix/arcentra/pkg/auth"
	"github.com/arcentrix/arcentra/pkg/http"
	"github.com/arcentrix/arcentra/pkg/http/jwt"
	"github.com/gofiber/fiber/v2"
)

func (rt *Router) userRouter(r fiber.Router, authMW fiber.Handler) {
	userGroup := r.Group("/users")
	{
		// Authentication routes (no authentication required)
		userGroup.Post("/login", rt.login)       // POST /users/login - user login
		userGroup.Post("/register", rt.register) // POST /users/register - user registration
		// 刷新令牌必须在访问令牌过期后仍可调用，因此不走 authMW，由 refresh_token 本身鉴权
		userGroup.Post("/refresh", sensitiveHTTPStatus, rt.refresh) // POST /users/refresh - refresh token

		// Session routes (authentication required)
		userGroup.Use(sensitiveHTTPStatus, authMW, rt.liveSensitiveUser())
		userGroup.Post("/logout", rt.logout) // POST /users/logout - user logout

		// User resource routes (authentication required)
		userGroup.Get("/", rt.platformAccess(consts.PermOrgManageMember), rt.getUserList)           // GET /users - list users with pagination
		userGroup.Get("/by-role", rt.platformAccess(consts.PermOrgManageMember), rt.getUsersByRole) // GET /users/by-role - get users by roleID or roleName
		userGroup.Get("/fetch", rt.fetchUserInfo)                                                   // GET /users/fetch - get current user info
		userGroup.Post("/invite", rt.platformAccess(consts.PermOrgManageMember), rt.addUser)        // POST /users/invite - invite user
		userGroup.Put("/:userID", rt.selfOrUserAdmin(), rt.updateUser)                              // PUT /users/:id - update user info
		userGroup.Put("/:userID/password", rt.selfOrUserAdmin(), rt.resetPassword)                  // PUT /users/:id/password - reset user password
		userGroup.Post("/fetch/avatar", rt.uploadAvatar)                                            // POST /users/me/avatar - upload user avatar
		// userGroup.Get("/:id", rt.getUser)          // GET /users/:id - get specific user (to be implemented)
		// userGroup.Delete("/:id", rt.deleteUser)    // DELETE /users/:id - delete user (to be implemented)
	}
}

func (rt *Router) login(c *fiber.Ctx) error {
	var login *model.Login
	if err := c.BodyParser(&login); err != nil {
		return http.Err(c, http.Failed.Code, err.Error())
	}

	if login == nil || login.Password == "" || login.Username == "" && login.Email == "" {
		return http.Err(c, http.Failed.Code, "username or email and password are required")
	}
	userService := rt.Services.User
	user, err := userService.Login(login, rt.HTTP.Auth)
	if err != nil {
		return http.Err(c, http.Failed.Code, err.Error())
	}

	result := make(map[string]any)
	result["token"] = user.Token
	result["role"] = user.Role
	result["initialRoutes"] = user.Routes

	return http.Detail(c, result)
}

func (rt *Router) register(c *fiber.Ctx) error {
	var register *model.Register
	userLogic := rt.Services.User
	if err := c.BodyParser(&register); err != nil {
		return http.Err(c, http.Failed.Code, err.Error())
	}

	if err := userLogic.Register(register); err != nil {
		return http.Err(c, http.Failed.Code, err.Error())
	}

	return http.NotDetail(c)
}

func (rt *Router) refresh(c *fiber.Ctx) error {
	userLogic := rt.Services.User
	sessionUserID := auth.CurrentUserID(c, rt.HTTP.Auth.SecretKey)
	requested := c.Query("userID")
	if requested != "" && sessionUserID != "" && requested != sessionUserID {
		return sensitiveError(c, 403, "session owner mismatch")
	}
	refreshToken := refreshTokenFromRequest(c)
	if refreshToken == "" {
		return http.Err(c, http.TokenBeEmpty.Code, http.TokenBeEmpty.Msg)
	}
	// 访问令牌过期后仍需能刷新，所以用户以 refresh_token 绑定的 Subject 为准
	userID, err := jwt.RefreshTokenSubject(refreshToken, rt.HTTP.Auth.SecretKey)
	if err != nil {
		return http.Err(c, http.InvalidToken.Code, http.InvalidToken.Msg)
	}
	if userID == "" {
		// 兼容旧版本签发、没有 Subject 的 refresh_token
		userID = sessionUserID
	}
	if userID == "" {
		return http.Err(c, http.InvalidToken.Code, http.InvalidToken.Msg)
	}
	if sessionUserID != "" && sessionUserID != userID {
		return sensitiveError(c, 403, "session owner mismatch")
	}
	if requested != "" && requested != userID {
		return sensitiveError(c, 403, "session owner mismatch")
	}
	// 已禁用或已删除的用户不能续期
	if rt.Services == nil || rt.Services.Repos() == nil {
		return sensitiveError(c, 503, "authorization is unavailable")
	}
	if _, subjectErr := currentApprovalSubject(c.UserContext(), rt.Services.Repos(), userID); subjectErr != nil {
		return sensitiveError(c, 403, "current user access denied")
	}

	token, err := userLogic.Refresh(userID, refreshToken, &rt.HTTP.Auth)
	if err != nil {
		return http.Err(c, http.InvalidToken.Code, http.InvalidToken.Msg)
	}
	c.Locals("sensitiveAuthorized", true)

	return http.Detail(c, token)
}

// refreshTokenFromRequest 按 query、JSON 请求体、refreshToken Cookie 的顺序读取刷新令牌
func refreshTokenFromRequest(c *fiber.Ctx) string {
	if value := strings.TrimSpace(c.Query("refreshToken")); value != "" {
		return value
	}
	if len(c.Body()) > 0 {
		var body struct {
			RefreshToken string `json:"refreshToken"`
		}
		if err := c.BodyParser(&body); err == nil {
			if value := strings.TrimSpace(body.RefreshToken); value != "" {
				return value
			}
		}
	}
	return strings.TrimSpace(c.Cookies("refreshToken"))
}

func (rt *Router) logout(c *fiber.Ctx) error {
	userLogic := rt.Services.User

	claims, err := auth.ParseAuthorizationToken(c, rt.HTTP.Auth.SecretKey)
	if err != nil {
		return http.Err(c, http.Failed.Code, err.Error())
	}

	if err := userLogic.Logout(claims.UserID); err != nil {
		return http.Err(c, http.Failed.Code, err.Error())
	}

	return http.NotDetail(c)
}

type inviteUserRequest struct {
	Email string `json:"email"`
	Role  string `json:"role"`
}

func (rt *Router) addUser(c *fiber.Ctx) error {
	var req inviteUserRequest
	if err := c.BodyParser(&req); err != nil {
		return http.Err(c, http.BadRequest.Code, "invalid request body")
	}
	if req.Email == "" {
		return http.Err(c, http.BadRequest.Code, "email is required")
	}
	invitedBy := ""
	if claims, err := auth.ParseAuthorizationToken(c, rt.HTTP.Auth.SecretKey); err == nil {
		invitedBy = claims.UserID
	}
	userID, err := rt.Services.User.InviteUser(c.Context(), req.Email, req.Role, invitedBy)
	if err != nil {
		return http.Err(c, http.Failed.Code, err.Error())
	}
	return http.Detail(c, fiber.Map{
		"userId": userID,
		"email":  req.Email,
		"role":   req.Role,
	})
}

func (rt *Router) updateUser(c *fiber.Ctx) error {
	var updateReq *model.UpdateUserReq
	userLogic := rt.Services.User
	if err := c.BodyParser(&updateReq); err != nil {
		return http.Err(c, http.BadRequest.Code, "invalid request body")
	}

	userID := sensitiveTargetUserID(c)
	if userID == "" {
		return http.Err(c, http.BadRequest.Code, "user id is required")
	}

	if updateReq == nil {
		return sensitiveError(c, 400, "user update is required")
	}
	if updateReq.IsEnabled != nil {
		if err := rt.requirePlatform(c, consts.PermOrgManageMember); err != nil || c.Response().StatusCode() != 200 {
			return err
		}
	}
	if err := userLogic.UpdateUser(userID, updateReq); err != nil {
		return http.Err(c, http.Failed.Code, http.Failed.Msg)
	}

	return http.NotDetail(c)
}

func (rt *Router) fetchUserInfo(c *fiber.Ctx) error {
	var user *model.UserInfo
	userLogic := rt.Services.User

	claims, err := auth.ParseAuthorizationToken(c, rt.HTTP.Auth.SecretKey)
	if err != nil {
		return http.Err(c, http.Failed.Code, err.Error())
	}

	user, err = userLogic.FetchUserInfo(claims.UserID)
	if err != nil {
		return http.Err(c, http.Failed.Code, err.Error())
	}

	return http.Detail(c, user)
}

// getUserList gets user list with pagination
func (rt *Router) getUserList(c *fiber.Ctx) error {
	userLogic := rt.Services.User

	// Support both "page" and "pageNum" parameters
	pageNum := rt.HTTP.QueryInt(c, "pageNum")
	if pageNum == 0 {
		pageNum = rt.HTTP.QueryInt(c, "page")
	}
	if pageNum == 0 {
		pageNum = 1
	}

	pageSize := rt.HTTP.QueryInt(c, "pageSize")
	if pageSize == 0 {
		pageSize = 10
	}

	users, count, err := userLogic.GetUserList(pageNum, pageSize)
	if err != nil {
		return http.Err(c, http.Failed.Code, err.Error())
	}

	// build response without created_at and updated_at
	type UserResponse struct {
		UserID           string     `json:"userId"`
		Username         string     `json:"username"`
		FullName         string     `json:"fullName"`
		Avatar           string     `json:"avatar"`
		Email            string     `json:"email"`
		Phone            string     `json:"phone"`
		IsEnabled        int        `json:"isEnabled"`
		LastLoginAt      *time.Time `json:"lastLoginAt"`
		InvitationStatus string     `json:"invitationStatus"`
		RoleName         *string    `json:"roleName"` // 角色名称
	}

	var response []UserResponse
	for _, user := range users {
		response = append(response, UserResponse{
			UserID:           user.UserID,
			Username:         user.Username,
			FullName:         user.FullName,
			Avatar:           user.Avatar,
			Email:            user.Email,
			Phone:            user.Phone,
			IsEnabled:        user.IsEnabled,
			LastLoginAt:      user.LastLoginAt,
			InvitationStatus: user.InvitationStatus,
			RoleName:         user.RoleName,
		})
	}

	result := make(map[string]any)
	result["users"] = response
	result["count"] = count
	result["pageNum"] = pageNum
	result["pageSize"] = pageSize

	return http.Detail(c, result)
}

// getUsersByRole GET /users/by-role - get users by roleID or roleName
func (rt *Router) getUsersByRole(c *fiber.Ctx) error {
	userLogic := rt.Services.User

	roleID := c.Query("roleID")
	roleName := c.Query("roleName")

	if roleID == "" && roleName == "" {
		return http.Err(c, http.BadRequest.Code, "roleID or roleName is required")
	}

	// Support both "page" and "pageNum" parameters
	pageNum := rt.HTTP.QueryInt(c, "pageNum")
	if pageNum == 0 {
		pageNum = rt.HTTP.QueryInt(c, "page")
	}
	if pageNum == 0 {
		pageNum = 1
	}

	pageSize := rt.HTTP.QueryInt(c, "pageSize")
	if pageSize == 0 {
		pageSize = 10
	}

	users, count, err := userLogic.GetUsersByRole(roleID, roleName, pageNum, pageSize)
	if err != nil {
		return http.Err(c, http.Failed.Code, err.Error())
	}

	// build response without created_at and updated_at
	type UserResponse struct {
		UserID           string     `json:"userId"`
		Username         string     `json:"username"`
		FullName         string     `json:"fullName"`
		Avatar           string     `json:"avatar"`
		Email            string     `json:"email"`
		Phone            string     `json:"phone"`
		IsEnabled        int        `json:"isEnabled"`
		LastLoginAt      *time.Time `json:"lastLoginAt"`
		InvitationStatus string     `json:"invitationStatus"`
		RoleName         *string    `json:"roleName"` // 角色名称
	}

	var response []UserResponse
	for _, user := range users {
		response = append(response, UserResponse{
			UserID:           user.UserID,
			Username:         user.Username,
			FullName:         user.FullName,
			Avatar:           user.Avatar,
			Email:            user.Email,
			Phone:            user.Phone,
			IsEnabled:        user.IsEnabled,
			LastLoginAt:      user.LastLoginAt,
			InvitationStatus: user.InvitationStatus,
			RoleName:         user.RoleName,
		})
	}

	result := make(map[string]any)
	result["users"] = response
	result["count"] = count
	result["pageNum"] = pageNum
	result["pageSize"] = pageSize

	return http.Detail(c, result)
}

// resetPassword resets user password
func (rt *Router) resetPassword(c *fiber.Ctx) error {
	userLogic := rt.Services.User

	// get user ID from path parameter
	userID := sensitiveTargetUserID(c)
	if userID == "" {
		return http.Err(c, http.BadRequest.Code, "user id is required")
	}

	var req model.ResetPasswordReq
	if err := c.BodyParser(&req); err != nil {
		return http.Err(c, http.BadRequest.Code, "invalid request parameters")
	}

	// validate required fields
	if req.NewPassword == "" {
		return http.Err(c, http.BadRequest.Code, "newPassword is required")
	}

	if err := userLogic.ResetPassword(userID, &req); err != nil {
		return http.Err(c, http.Failed.Code, err.Error())
	}

	return http.NotDetail(c)
}

// uploadAvatar uploads avatar for current user
func (rt *Router) uploadAvatar(c *fiber.Ctx) error {
	userService := rt.Services.User
	uploadService := rt.Services.Upload

	// get current user ID from token
	claims, err := auth.ParseAuthorizationToken(c, rt.HTTP.Auth.SecretKey)
	if err != nil {
		return http.Err(c, http.Failed.Code, err.Error())
	}

	// get file from form
	file, err := c.FormFile("file")
	if err != nil {
		return http.Err(c, http.BadRequest.Code, "file is required")
	}

	// upload avatar to object storage
	response, err := uploadService.UploadAvatar(c.Context(), file, claims.UserID)
	if err != nil {
		return http.Err(c, http.Failed.Code, err.Error())
	}

	// update user avatar in database with complete URL
	if err := userService.UpdateAvatar(claims.UserID, response.FileURL); err != nil {
		return http.Err(c, http.Failed.Code, err.Error())
	}

	// prepare response with avatar URL
	result := map[string]interface{}{
		"fileUrl":      response.FileURL,
		"originalName": response.OriginalName,
		"size":         response.Size,
		"contentType":  response.ContentType,
		"storageId":    response.StorageID,
		"storageType":  response.StorageType,
		"uploadTime":   response.UploadTime,
	}

	return http.Detail(c, result)
}
