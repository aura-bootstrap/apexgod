package core

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
)

// admin.go /admin/* 管理 API:登录换无状态签名会话令牌 + 角色闸 + IP 限频/爆破锁 + 路由。
// root 拥有所有功能管理权(账号 users* + 业务 cards/params/audit),admin 只管业务;
// me/password/logout 两者皆可。全部写审计,actor=真实用户名(操作留痕到人)。
// 去 project 重构(remove-project-concept):本服务为峰神单项目专用,业务路由不再校验/接收项目号;
// 请求体或 query 里残留的 project 字段一律忽略。

// AdminReq 管理端请求体:业务字段 + 账户/会话/乐观锁字段。
// 去 project 重构后不再有 Project 字段;老客户端上行的 project 键被 json 解码忽略。
type AdminReq struct {
	Reason            string            `json:"reason"`
	Count             int               `json:"count"`
	Batch             string            `json:"batch"`
	ValidDays         int64             `json:"valid_days"`
	Note              string            `json:"note"`
	GenerationDev     bool              `json:"generation_dev"`
	Payload           json.RawMessage   `json:"payload"`
	Provider          Provider          `json:"provider"`
	Key               string            `json:"key"`
	HighlightProvider HighlightProvider `json:"highlight_provider,omitempty"`

	// 账户 / 会话 / 乐观锁
	Username        string `json:"username"`         // 登录、建号
	Password        string `json:"password"`         // 登录口令
	CurrentPassword string `json:"current_password"` // 改自己密码:当前密码
	NewPassword     string `json:"new_password"`     // 建号/改密/重置:新密码
	Status          string `json:"status"`           // 禁用/启用:active|disabled
	Version         int64  `json:"version"`          // 账号乐观锁版本
	BaseVersion     int64  `json:"base_version"`     // 参数乐观锁:加载时的版本

	// 配置版本锁定(见 paramlock.go)
	MaxClientVersion string `json:"max_client_version"` // 新建锁定线:服务的客户端版本上界(闭区间)
}

// handleAdmin 鉴权 + 角色闸 + 路由。login 免认证;其余先 ResolveSession 得 *User。
func (s *Server) handleAdmin(ctx context.Context, req Request) Resp {
	ip := req.SourceIP
	parts, seg := adminParts(req.Path)

	// 登录:免认证,独立爆破锁(scope=login,id=用户名+IP;另有每 IP 总量桶)
	if seg == "login" {
		return s.handleLogin(ctx, req, ip)
	}

	// 换发:不走会话鉴权(会话可能已过期),只接受记住令牌(kind=r);
	// 成功签发新 12h 会话 + 新 30d 记住令牌(旋转)。持有记住令牌者即已通过验签的认证方,
	// HMAC 签名不可爆破,故不另设爆破锁;吊销仍走 pass_epoch。
	if seg == "renew" && req.Method == "POST" {
		return s.handleRenew(ctx, req)
	}

	// 其余管理端点:IP 限频(fail-closed)+ 会话鉴权
	if rem, err := s.LockedFor(ctx, "admin", ip); err != nil {
		return errResp(CodeServerBusy, "限频服务异常,请稍后重试")
	} else if rem > 0 {
		return rateLimitedResp(rem)
	}
	if n, err := s.Hit(ctx, "admin", ip, 60); err != nil {
		return errResp(CodeServerBusy, "限频服务异常,请稍后重试")
	} else if n > 60 {
		return rateLimitedResp(60)
	}
	user, err := s.ResolveSession(ctx, req.AuthHeader)
	if err != nil {
		return toResp(err)
	}

	q := parseQuery(req)

	// 角色闸(服务端为准):不符 → FORBIDDEN(403)
	switch seg {
	case "users":
		if user.Role != RoleRoot {
			return errResp(CodeForbidden, "无权管理账号(仅超级管理员 root)")
		}
	case "cards", "params", "audit":
		// root 拥有所有功能管理权;admin 只管业务(两者皆可)
		if user.Role != RoleAdmin && user.Role != RoleRoot {
			return errResp(CodeForbidden, "无权访问业务数据")
		}
	case "me", "password", "logout":
		// 两角色皆可
	default:
		return errResp(CodeBadRequest, "未知管理路由: "+req.Path)
	}

	track := ConfigTrackV2
	if seg == "params" {
		track, err = configTrackFromAdminRequest(req)
		if err != nil {
			return toResp(err)
		}
	}

	var body AdminReq
	if len(req.Body) > 0 {
		if err := json.Unmarshal(req.Body, &body); err != nil {
			if seg == "params" {
				return toRespForTrack(cerr(CodeBadRequest, "请求体不是合法 JSON"), track)
			}
			return errResp(CodeBadRequest, "请求体不是合法 JSON")
		}
	}

	actor := user.Username
	switch {
	// ---- 会话自身 ----
	case seg == "me" && req.Method == "GET":
		b, _ := json.Marshal(map[string]string{"username": user.Username, "role": user.Role})
		return Resp{OK: true, Message: string(b)}
	case seg == "logout" && req.Method == "POST":
		// 服务端吊销:bump pass_epoch → 该账号所有在途令牌立即失效
		if err := s.RevokeSessions(ctx, actor); err != nil {
			return toResp(err)
		}
		return Resp{OK: true, Message: "已登出(会话已吊销)"}
	case seg == "password" && req.Method == "POST":
		if err := s.ChangeOwnPassword(ctx, actor, body.CurrentPassword, body.NewPassword); err != nil {
			return toResp(err)
		}
		return Resp{OK: true, Message: "密码已修改,请重新登录"}

	// ---- 账号管理(root)----
	case seg == "users" && len(parts) == 1 && req.Method == "GET":
		users, err := s.ListUsers(ctx)
		if err != nil {
			return toResp(err)
		}
		b, _ := json.Marshal(users)
		return Resp{OK: true, Message: string(b)}
	case seg == "users" && len(parts) == 1 && req.Method == "POST":
		if err := s.CreateAdmin(ctx, actor, body.Username, body.NewPassword); err != nil {
			return toResp(err)
		}
		return Resp{OK: true, Message: "账号已创建"}
	case seg == "users" && len(parts) == 3 && parts[2] == "status" && req.Method == "POST":
		if err := s.SetUserStatus(ctx, actor, parts[1], body.Status, body.Version); err != nil {
			return toResp(err)
		}
		return Resp{OK: true, Message: "状态已更新"}
	case seg == "users" && len(parts) == 3 && parts[2] == "password" && req.Method == "POST":
		if err := s.ResetUserPassword(ctx, actor, parts[1], body.NewPassword, body.Version); err != nil {
			return toResp(err)
		}
		return Resp{OK: true, Message: "密码已重置"}
	case seg == "users" && len(parts) == 3 && parts[2] == "delete" && req.Method == "POST":
		if err := s.DeleteUser(ctx, actor, parts[1], body.Version); err != nil {
			return toResp(err)
		}
		return Resp{OK: true, Message: "账号已删除"}

	// ---- 业务(admin)----
	// 传统高光使用专用子路由和独立存储键，不进入 V2 payload 或 V3 ConfigRef/Provider 合约。
	case seg == "params" && len(parts) >= 2 && parts[1] == "highlight-export":
		return s.handleHighlightExportAdmin(ctx, req.Method, parts, body.Payload, actor, body.BaseVersion)
	case seg == "params" && len(parts) == 2 && parts[1] == "highlight" && req.Method == "GET":
		version, err := s.GetHighlightConfig(ctx, 0)
		if err != nil {
			return toResp(err)
		}
		statuses, err := s.HighlightSecretStatuses(ctx)
		if err != nil {
			return toResp(err)
		}
		return Resp{OK: true, ParamVersion: version.Version, Message: highlightConfigResponse(version, statuses)}
	case seg == "params" && len(parts) == 2 && parts[1] == "highlight" && req.Method == "PUT":
		version, err := s.PutHighlightConfig(ctx, body.Payload, actor, body.BaseVersion)
		if err != nil {
			return toResp(err)
		}
		statuses, err := s.HighlightSecretStatuses(ctx)
		if err != nil {
			return toResp(err)
		}
		return Resp{OK: true, ParamVersion: version.Version, Message: highlightConfigResponse(version, statuses)}
	case seg == "params" && len(parts) == 3 && parts[1] == "highlight" && parts[2] == "history" && req.Method == "GET":
		history, err := s.HighlightConfigHistory(ctx)
		if err != nil {
			return toResp(err)
		}
		payload, _ := json.Marshal(history)
		return Resp{OK: true, Message: string(payload)}
	case seg == "params" && len(parts) == 4 && parts[1] == "highlight" && parts[2] == "history" && req.Method == "GET":
		versionNumber, parseErr := strconv.ParseInt(parts[3], 10, 64)
		if parseErr != nil || versionNumber < 1 {
			return toResp(cerr(CodeBadRequest, "高光历史版本号须为正整数"))
		}
		version, err := s.GetHighlightConfig(ctx, versionNumber)
		if err != nil {
			return toResp(err)
		}
		return Resp{OK: true, ParamVersion: version.Version, Message: highlightVersionHistoryDetail(version)}
	case seg == "params" && len(parts) == 2 && parts[1] == "highlight-secret" && req.Method == "GET":
		statuses, err := s.HighlightSecretStatuses(ctx)
		if err != nil {
			return toResp(err)
		}
		payload, _ := json.Marshal(statuses)
		return Resp{OK: true, Message: string(payload)}
	case seg == "params" && len(parts) == 2 && parts[1] == "highlight-secret" && req.Method == "PUT":
		status, err := s.SetHighlightSecret(ctx, body.HighlightProvider, body.Key, actor)
		if err != nil {
			return toResp(err)
		}
		payload, _ := json.Marshal(status)
		return Resp{OK: true, IsSet: status.IsSet, MaskedKey: status.MaskedKey, UpdatedAt: status.UpdatedAt, Message: string(payload)}
	case seg == "params" && len(parts) == 3 && parts[1] == "highlight-secret" && parts[2] == "clear" && req.Method == "POST":
		status, err := s.ClearHighlightSecret(ctx, body.HighlightProvider, actor)
		if err != nil {
			return toResp(err)
		}
		payload, _ := json.Marshal(status)
		return Resp{OK: true, IsSet: status.IsSet, UpdatedAt: status.UpdatedAt, Message: string(payload)}
	case seg == "params" && len(parts) == 2 && parts[1] == "templates" && req.Method == "GET":
		if track != ConfigTrackV3 {
			return toRespForTrack(cerr(CodeBadRequest, "模板查询仅支持 V3"), track)
		}
		version := int64(0)
		if raw := q["version"]; raw != "" {
			parsed, parseErr := strconv.ParseInt(raw, 10, 64)
			if parseErr != nil || parsed < 1 {
				return toRespForTrack(cerr(CodeBadRequest, "配置版本 version 须为正整数"), track)
			}
			version = parsed
		}
		if q["page"] != "" || q["page_size"] != "" {
			page, pageSize := 1, 50
			var parseErr error
			if raw := q["page"]; raw != "" {
				page, parseErr = strconv.Atoi(raw)
				if parseErr != nil {
					return toRespForTrack(cerr(CodeBadRequest, "模板分页 page 须为正整数"), track)
				}
			}
			if raw := q["page_size"]; raw != "" {
				pageSize, parseErr = strconv.Atoi(raw)
				if parseErr != nil {
					return toRespForTrack(cerr(CodeBadRequest, "模板分页 page_size 须为 1~100"), track)
				}
			}
			rowVersion, templatePage, err := s.V3TemplateSummariesPage(ctx, version, page, pageSize)
			if err != nil {
				return toRespForTrack(err, track)
			}
			b, _ := json.Marshal(templatePage)
			return Resp{OK: true, ParamVersion: rowVersion, ConfigTrack: track, ContractVersion: V3ContractVersion, Message: string(b)}
		}
		rowVersion, templates, err := s.V3TemplateSummaries(ctx, version)
		if err != nil {
			return toRespForTrack(err, track)
		}
		b, _ := json.Marshal(map[string]any{"templates": templates})
		return Resp{OK: true, ParamVersion: rowVersion, ConfigTrack: track, ContractVersion: V3ContractVersion, Message: string(b)}
	case seg == "params" && len(parts) == 3 && parts[1] == "templates" && req.Method == "GET":
		if track != ConfigTrackV3 {
			return toRespForTrack(cerr(CodeBadRequest, "模板查询仅支持 V3"), track)
		}
		version := int64(0)
		if raw := q["version"]; raw != "" {
			parsed, parseErr := strconv.ParseInt(raw, 10, 64)
			if parseErr != nil || parsed < 1 {
				return toRespForTrack(cerr(CodeBadRequest, "配置版本 version 须为正整数"), track)
			}
			version = parsed
		}
		rowVersion, template, err := s.V3TemplateDetail(ctx, version, parts[2])
		if err != nil {
			return toRespForTrack(err, track)
		}
		b, _ := json.Marshal(map[string]any{"template": template})
		return Resp{OK: true, ParamVersion: rowVersion, ConfigTrack: track, ContractVersion: V3ContractVersion, Message: string(b)}
	case seg == "params" && len(parts) == 3 && parts[1] == "templates" && req.Method == "PUT":
		if track != ConfigTrackV3 {
			return toRespForTrack(cerr(CodeBadRequest, "模板编辑仅支持 V3"), track)
		}
		version, err := s.PutV3Template(ctx, parts[2], body.Payload, actor, body.BaseVersion)
		if err != nil {
			return toRespForTrack(err, track)
		}
		return Resp{OK: true, ParamVersion: version, ConfigTrack: track, ContractVersion: V3ContractVersion}
	case seg == "params" && len(parts) == 4 && parts[1] == "templates" && parts[3] == "delete" && req.Method == "POST":
		if track != ConfigTrackV3 {
			return toRespForTrack(cerr(CodeBadRequest, "模板编辑仅支持 V3"), track)
		}
		version, err := s.DeleteV3Template(ctx, parts[2], actor, body.BaseVersion)
		if err != nil {
			return toRespForTrack(err, track)
		}
		return Resp{OK: true, ParamVersion: version, ConfigTrack: track, ContractVersion: V3ContractVersion}
	case seg == "params" && len(parts) == 2 && parts[1] == "system" && req.Method == "GET":
		if track != ConfigTrackV3 {
			return toRespForTrack(cerr(CodeBadRequest, "系统配置仅支持 V3"), track)
		}
		payload, err := s.GetV3SystemConfig(ctx)
		if err != nil {
			return toRespForTrack(err, track)
		}
		statuses, err := s.ProviderSecretStatuses(ctx, track)
		if err != nil {
			return toRespForTrack(err, track)
		}
		return Resp{
			OK: true, ConfigTrack: track, ContractVersion: contractVersionForTrack(track),
			Message: string(payload), ProviderSecretStatus: &statuses,
		}
	case seg == "params" && len(parts) == 2 && parts[1] == "system" && req.Method == "PUT":
		if track != ConfigTrackV3 {
			return toRespForTrack(cerr(CodeBadRequest, "系统配置仅支持 V3"), track)
		}
		if err := s.PutV3SystemConfig(ctx, body.Payload, actor); err != nil {
			return toRespForTrack(err, track)
		}
		return Resp{OK: true, ConfigTrack: track, ContractVersion: contractVersionForTrack(track)}
	case seg == "params" && len(parts) == 2 && parts[1] == "provider-key" && req.Method == "PUT":
		status, err := s.SetProviderKey(ctx, track, body.Provider, body.Key, actor)
		if err != nil {
			return toRespForTrack(err, track)
		}
		return Resp{
			OK: true, ConfigTrack: track, ContractVersion: contractVersionForTrack(track),
			Provider: body.Provider, IsSet: status.IsSet, MaskedKey: status.MaskedKey, UpdatedAt: status.UpdatedAt,
		}
	case seg == "cards" && len(parts) == 2 && parts[1] == "next" && req.Method == "GET":
		// 批次自动累加:生成对话框只读展示下一个批次号(提交时 batch 留空由服务端分配)
		n, err := s.BatchNext(ctx)
		if err != nil {
			return toResp(err)
		}
		b, _ := json.Marshal(map[string]int64{"next": n})
		return Resp{OK: true, Message: string(b)}
	case seg == "cards" && len(parts) == 2 && parts[1] == "generate" && req.Method == "POST":
		keys, err := s.GenerateCards(ctx, GenerateSpec{
			Count: body.Count, Batch: body.Batch,
			ValidDays: body.ValidDays, Note: body.Note, GenerationDev: body.GenerationDev, Actor: actor,
		})
		if err != nil {
			return toResp(err)
		}
		return Resp{OK: true, Message: strings.Join(keys, "\n")}
	case seg == "cards" && len(parts) == 1 && req.Method == "GET":
		list, err := s.ListCards(ctx, CardFilter{
			Status: q["status"], Batch: q["batch"],
			KeyPrefix: q["key_prefix"], Machine: q["machine"],
			From: atoi64(q["from"]), To: atoi64(q["to"]),
			Limit: int(atoi64(q["limit"])), Cursor: q["cursor"],
		})
		if err != nil {
			return toResp(err)
		}
		b, _ := json.Marshal(list)
		return Resp{OK: true, Message: string(b)}
	case seg == "cards" && len(parts) == 2 && req.Method == "GET":
		key, err := NormalizeCardKey(parts[1])
		if err != nil {
			return errResp(CodeBadRequest, err.Error())
		}
		c, err := s.GetCard(ctx, key)
		if err != nil {
			return toResp(err)
		}
		b, _ := json.Marshal(c)
		return Resp{OK: true, Message: string(b)}
	case seg == "cards" && len(parts) == 3 && req.Method == "POST":
		key, err := NormalizeCardKey(parts[1])
		if err != nil {
			return errResp(CodeBadRequest, err.Error())
		}
		switch parts[2] {
		case "ban":
			err = s.Ban(ctx, key, body.Reason, actor)
		case "unban":
			err = s.Unban(ctx, key, body.Reason, actor)
		case "unbind":
			err = s.Unbind(ctx, key, body.Reason, actor)
		default:
			return errResp(CodeBadRequest, "未知管理操作: "+parts[2])
		}
		if err != nil {
			return toResp(err)
		}
		return Resp{OK: true}
	case seg == "params" && len(parts) == 1 && req.Method == "PUT":
		v, err := s.PutParams(ctx, body.Payload, actor, body.BaseVersion, track)
		if err != nil {
			return toRespForTrack(err, track)
		}
		return Resp{OK: true, ParamVersion: v, ConfigTrack: track, ContractVersion: contractVersionForTrack(track)}
	case seg == "params" && len(parts) == 1 && req.Method == "GET":
		row, err := s.GetParams(ctx, track)
		if err != nil {
			return toRespForTrack(err, track)
		}
		if track == ConfigTrackV3 {
			row.Payload, err = projectV3UserPayload(row.Payload)
			if err != nil {
				return toRespForTrack(err, track)
			}
		}
		resp := Resp{OK: true, ParamVersion: row.Version, ConfigTrack: track, ContractVersion: contractVersionForTrack(track), Message: string(row.Payload)}
		if track == ConfigTrackV3 {
			statuses, statusErr := s.ProviderSecretStatuses(ctx, track)
			if statusErr != nil {
				return toRespForTrack(statusErr, track)
			}
			resp.ProviderSecretStatus = &statuses
		}
		return resp
	case seg == "params" && len(parts) == 2 && parts[1] == "history" && req.Method == "GET":
		list, err := s.ParamsHistory(ctx, track)
		if err != nil {
			return toRespForTrack(err, track)
		}
		b, _ := json.Marshal(list)
		return Resp{OK: true, ConfigTrack: track, ContractVersion: contractVersionForTrack(track), Message: string(b)}
	case seg == "params" && len(parts) == 3 && parts[1] == "history" && req.Method == "GET":
		v, perr := strconv.ParseInt(parts[2], 10, 64)
		if perr != nil {
			return toRespForTrack(cerr(CodeBadRequest, "历史版本号须为整数: "+parts[2]), track)
		}
		d, err := s.GetParamsHistoryDetail(ctx, v, track)
		if err != nil {
			return toRespForTrack(err, track)
		}
		if track == ConfigTrackV3 {
			d.Payload, err = projectV3UserPayload(d.Payload)
			if err != nil {
				return toRespForTrack(err, track)
			}
		}
		b, _ := json.Marshal(d)
		return Resp{OK: true, ParamVersion: d.Version, ConfigTrack: track, ContractVersion: contractVersionForTrack(track), Message: string(b)}
	case seg == "params" && len(parts) == 2 && parts[1] == "rollback" && req.Method == "POST":
		v, err := s.RollbackParams(ctx, body.Version, actor, track)
		if err != nil {
			return toRespForTrack(err, track)
		}
		return Resp{OK: true, ParamVersion: v, ConfigTrack: track, ContractVersion: contractVersionForTrack(track)}
	// ---- 配置版本锁定(见 paramlock.go):锁定线只读,不提供编辑与回滚 ----
	case seg == "params" && len(parts) == 2 && parts[1] == "locks" && req.Method == "GET":
		list, err := s.ParamLocks(ctx, track)
		if err != nil {
			return toRespForTrack(err, track)
		}
		b, _ := json.Marshal(list)
		return Resp{OK: true, ConfigTrack: track, ContractVersion: contractVersionForTrack(track), Message: string(b)}
	case seg == "params" && len(parts) == 2 && parts[1] == "locks" && req.Method == "POST":
		e, err := s.CreateParamLock(ctx, body.Version, body.MaxClientVersion, actor, track)
		if err != nil {
			return toRespForTrack(err, track)
		}
		b, _ := json.Marshal(e)
		return Resp{OK: true, ParamVersion: e.Version, ConfigTrack: track, ContractVersion: contractVersionForTrack(track), Message: string(b)}
	case seg == "params" && len(parts) == 3 && parts[1] == "locks" && req.Method == "GET":
		id, perr := strconv.ParseInt(parts[2], 10, 64)
		if perr != nil || id < 1 {
			return toRespForTrack(cerr(CodeBadRequest, "锁定配置 ID 须为正整数: "+parts[2]), track)
		}
		d, err := s.GetParamLock(ctx, id, track)
		if err != nil {
			return toRespForTrack(err, track)
		}
		if track == ConfigTrackV3 {
			d.Payload, err = projectV3UserPayload(d.Payload)
			if err != nil {
				return toRespForTrack(err, track)
			}
		}
		b, _ := json.Marshal(d)
		return Resp{OK: true, ParamVersion: d.Version, ConfigTrack: track, ContractVersion: contractVersionForTrack(track), Message: string(b)}
	case seg == "params" && len(parts) == 4 && parts[1] == "locks" && parts[3] == "delete" && req.Method == "POST":
		id, perr := strconv.ParseInt(parts[2], 10, 64)
		if perr != nil || id < 1 {
			return toRespForTrack(cerr(CodeBadRequest, "锁定配置 ID 须为正整数: "+parts[2]), track)
		}
		if err := s.DeleteParamLock(ctx, id, actor, track); err != nil {
			return toRespForTrack(err, track)
		}
		return Resp{OK: true, ConfigTrack: track, ContractVersion: contractVersionForTrack(track)}
	case seg == "audit" && len(parts) == 1 && req.Method == "GET":
		// 去 project 重构后审计按 pk 查询,两个互斥维度:
		//   ?card_key=<KEY>  业务卡审计(pk=裸授权码;"*"/"__"前缀为生成/参数占位,跳归一化)
		//   ?account=<user>  账号管理审计(pk=__admin__#<user>)
		ck, acct := q["card_key"], q["account"]
		var pk string
		switch {
		case ck != "" && acct != "":
			return errResp(CodeBadRequest, "card_key 与 account 互斥,只能二选一")
		case ck != "":
			// 授权码归一化仅限真实授权码;"*"(生成审计)/"__"前缀(__params__ 等占位)原样放行
			if ck != "*" && !strings.HasPrefix(ck, "__") {
				var err error
				if ck, err = NormalizeCardKey(ck); err != nil {
					return errResp(CodeBadRequest, err.Error())
				}
			}
			pk = ck
		case acct != "":
			pk = adminAuditPrefix + "#" + acct
		default:
			return errResp(CodeBadRequest, "缺少 card_key 或 account 查询参数")
		}
		list, err := s.AuditList(ctx, pk)
		if err != nil {
			return toResp(err)
		}
		b, _ := json.Marshal(list)
		return Resp{OK: true, Message: string(b)}
	default:
		if seg == "params" {
			return toRespForTrack(cerr(CodeBadRequest, "未知管理路由: "+req.Path), track)
		}
		return errResp(CodeBadRequest, "未知管理路由: "+req.Path)
	}
}

// handleLogin 校验用户名/密码 → 签发会话令牌。
// 限频两道(fail-closed):每 IP 总量 20/min(防批量扫号) + 用户名@IP 连续失败 10 次锁 30min。
func (s *Server) handleLogin(ctx context.Context, req Request, ip string) Resp {
	if req.Method != "POST" {
		return errResp(CodeBadRequest, "登录须用 POST")
	}
	var body AdminReq
	if len(req.Body) > 0 {
		if err := json.Unmarshal(req.Body, &body); err != nil {
			return errResp(CodeBadRequest, "请求体不是合法 JSON")
		}
	}
	body.Username = strings.TrimSpace(body.Username)
	if body.Username == "" || body.Password == "" {
		return errResp(CodeBadRequest, "请输入用户名和密码")
	}
	if n, err := s.Hit(ctx, "loginip", ip, 60); err != nil {
		return errResp(CodeServerBusy, "限频服务异常,请稍后重试")
	} else if n > 20 {
		return rateLimitedResp(60)
	}
	lockID := body.Username + "@" + ip
	if rem, err := s.LockedFor(ctx, "login", lockID); err != nil {
		return errResp(CodeServerBusy, "限频服务异常,请稍后重试")
	} else if rem > 0 {
		return rateLimitedResp(rem)
	}
	u, err := s.Login(ctx, body.Username, body.Password)
	if err != nil {
		if lock, lerr := s.FailLock(ctx, "login", lockID, 10, 1800); lerr == nil && lock > 0 {
			r := toResp(err)
			r.Message += "(连续失败过多,已锁定 30 分钟)"
			return r
		}
		return toResp(err)
	}
	_ = s.ResetFail(ctx, "login", lockID)
	tok, err := s.IssueSession(u)
	if err != nil {
		return toResp(err)
	}
	// 记住令牌(30d,kind=r):客户端持久化它而非密码,启动经 renew 换发新会话;
	// 响应仅增字段,旧客户端忽略不受影响。
	rtok, err := s.IssueRemember(u)
	if err != nil {
		return toResp(err)
	}
	b, _ := json.Marshal(map[string]string{"token": tok, "remember_token": rtok, "username": u.Username, "role": u.Role})
	return Resp{OK: true, Message: string(b)}
}

// handleRenew 记住令牌换发新会话:验签/kind/验期/status/epoch 全过 →
// 新 12h 会话 + 新 30d 记住令牌(旋转)。失败统一 UNAUTHORIZED(客户端清持久化回登录页)。
func (s *Server) handleRenew(ctx context.Context, req Request) Resp {
	u, err := s.ResolveRemember(ctx, req.AuthHeader)
	if err != nil {
		return toResp(err)
	}
	tok, err := s.IssueSession(u)
	if err != nil {
		return toResp(err)
	}
	rtok, err := s.IssueRemember(u)
	if err != nil {
		return toResp(err)
	}
	b, _ := json.Marshal(map[string]string{"token": tok, "remember_token": rtok, "username": u.Username, "role": u.Role})
	return Resp{OK: true, Message: string(b)}
}

// adminParts 从 /admin/... 路径拆出段序列与首段(query 由 parseQuery 另行解析)。
func adminParts(path string) ([]string, string) {
	rest := strings.TrimPrefix(path, "/admin/")
	if i := strings.Index(rest, "?"); i >= 0 {
		rest = rest[:i]
	}
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	seg := ""
	if len(parts) > 0 {
		seg = parts[0]
	}
	return parts, seg
}

// configTrackFromAdminRequest 是管理配置接口唯一选轨入口。只有 track 完全缺失才兼容 V2；
// 空值、非法值、重复值及非法 query 编码都直接拒绝，body 不参与选轨。
func configTrackFromAdminRequest(req Request) (ConfigTrack, error) {
	rawQuery := ""
	if i := strings.Index(req.Path, "?"); i >= 0 {
		rawQuery = req.Path[i+1:]
	}
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "", cerr(CodeBadRequest, "query 编码非法")
	}
	tracks, present := values["track"]
	if !present {
		return ConfigTrackV2, nil
	}
	if len(tracks) != 1 {
		return "", cerr(CodeBadRequest, "track 只能指定一次")
	}
	track, err := ParseConfigTrack(tracks[0])
	if err != nil {
		return "", cerr(CodeBadRequest, "track 须为 v2 或 v3")
	}
	return track, nil
}

func parseQuery(req Request) map[string]string {
	// devlocal 把 query 拼进 Path;Lambda 入口从 RawQueryString 拆。
	// 值须 URL 解码:管理端 Uri.queryParameters 会百分号编码('=' → %3D、空格 → %20 等),
	// 不解码则带填充的旧游标/含空格的批次名全坏(审计发现 #7)。
	q := map[string]string{}
	if i := strings.Index(req.Path, "?"); i >= 0 {
		for _, kv := range strings.Split(req.Path[i+1:], "&") {
			if j := strings.Index(kv, "="); j >= 0 {
				k, err1 := url.QueryUnescape(kv[:j])
				v, err2 := url.QueryUnescape(kv[j+1:])
				if err1 == nil && err2 == nil {
					q[k] = v
				}
			}
		}
	}
	return q
}

func atoi64(s string) int64 {
	var n int64
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int64(r-'0')
	}
	return n
}
