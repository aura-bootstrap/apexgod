package core

import (
	"context"
	"encoding/json"
	"fmt"
)

type V3TemplateSummary struct {
	ID      string `json:"id"`
	Version int64  `json:"version"`
	Name    string `json:"name"`
}

type V3TemplateSummaryPage struct {
	Templates  []V3TemplateSummary `json:"templates"`
	Page       int                 `json:"page"`
	PageSize   int                 `json:"page_size"`
	Total      int                 `json:"total"`
	TotalPages int                 `json:"total_pages"`
}

func v3TemplatesFromRow(row *ParamsRow) ([]V3TextTemplate, error) {
	root, err := decodeV3PayloadWithGenerationDefaults(row.Payload)
	if err != nil {
		return nil, err
	}
	if err := validateV3UserPayload(root); err != nil {
		return nil, err
	}
	rawTemplates := root["server"].(map[string]any)["templates"].([]any)
	templates := make([]V3TextTemplate, 0, len(rawTemplates))
	for _, rawTemplate := range rawTemplates {
		templates = append(templates, v3TextTemplateFromConfig(rawTemplate.(map[string]any)))
	}
	return templates, nil
}

func v3TemplateSummaries(templates []V3TextTemplate) []V3TemplateSummary {
	summaries := make([]V3TemplateSummary, 0, len(templates))
	for _, template := range templates {
		summaries = append(summaries, V3TemplateSummary{ID: template.ID, Version: template.Version, Name: template.Name})
	}
	return summaries
}

func V3ClientTemplateParams(row *ParamsRow, query, templateID string) (map[string]any, error) {
	templates, err := v3TemplatesFromRow(row)
	if err != nil {
		return nil, err
	}
	switch query {
	case "summaries":
		return map[string]any{"contract_version": V3ContractVersion, "templates": v3TemplateSummaries(templates)}, nil
	case "detail":
		for _, template := range templates {
			if template.ID == templateID {
				return map[string]any{"contract_version": V3ContractVersion, "template": template}, nil
			}
		}
		return nil, cerr(CodeTemplateInvalid, "所选模板不存在")
	default:
		return nil, cerr(CodeBadRequest, "V3 template_query 非法")
	}
}

func (s *Server) v3TemplateRow(ctx context.Context, version int64) (*ParamsRow, error) {
	if version > 0 {
		detail, err := s.GetParamsHistoryDetail(ctx, version, ConfigTrackV3)
		if err != nil {
			return nil, err
		}
		return &ParamsRow{Version: detail.Version, Payload: detail.Payload}, nil
	}
	row, found, err := s.store.getParams(ctx, ConfigTrackV3)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, &codedError{code: CodeNoParams, msg: "本配置轨道尚未配置参数,请先保存", track: ConfigTrackV3}
	}
	return row, nil
}

func (s *Server) V3TemplateSummaries(ctx context.Context, version int64) (int64, []V3TemplateSummary, error) {
	row, err := s.v3TemplateRow(ctx, version)
	if err != nil {
		return 0, nil, err
	}
	templates, err := v3TemplatesFromRow(row)
	if err != nil {
		return 0, nil, err
	}
	return row.Version, v3TemplateSummaries(templates), nil
}

func (s *Server) V3TemplateSummariesPage(ctx context.Context, version int64, page, pageSize int) (int64, V3TemplateSummaryPage, error) {
	if page < 1 || pageSize < 1 || pageSize > 100 {
		return 0, V3TemplateSummaryPage{}, cerr(CodeBadRequest, "模板分页 page 须为正整数且 page_size 须为 1~100")
	}
	row, err := s.v3TemplateRow(ctx, version)
	if err != nil {
		return 0, V3TemplateSummaryPage{}, err
	}
	templates, err := v3TemplatesFromRow(row)
	if err != nil {
		return 0, V3TemplateSummaryPage{}, err
	}
	total := len(templates)
	totalPages := (total + pageSize - 1) / pageSize
	if totalPages == 0 {
		totalPages = 1
	}
	if page > totalPages {
		page = totalPages
	}
	start := (page - 1) * pageSize
	end := start + pageSize
	if end > total {
		end = total
	}
	return row.Version, V3TemplateSummaryPage{
		Templates: v3TemplateSummaries(templates[start:end]), Page: page, PageSize: pageSize, Total: total, TotalPages: totalPages,
	}, nil
}

func (s *Server) V3TemplateDetail(ctx context.Context, version int64, templateID string) (int64, V3TextTemplate, error) {
	if !v3TemplateIDPattern.MatchString(templateID) {
		return 0, V3TextTemplate{}, cerr(CodeBadRequest, "模板 ID 非法")
	}
	row, err := s.v3TemplateRow(ctx, version)
	if err != nil {
		return 0, V3TextTemplate{}, err
	}
	templates, err := v3TemplatesFromRow(row)
	if err != nil {
		return 0, V3TextTemplate{}, err
	}
	for _, template := range templates {
		if template.ID == templateID {
			return row.Version, template, nil
		}
	}
	return 0, V3TextTemplate{}, cerr(CodeTemplateInvalid, "所选模板不存在")
}

func (s *Server) PutV3Template(ctx context.Context, templateID string, payload json.RawMessage, actor string, baseVersion int64) (int64, error) {
	if !v3TemplateIDPattern.MatchString(templateID) {
		return 0, cerr(CodeBadRequest, "模板 ID 非法")
	}
	template, err := decodeDynamicObject(payload)
	if err != nil {
		return 0, cerr(CodeBadRequest, "模板须为合法 JSON 对象")
	}
	if id, present := template["id"]; present && id != templateID {
		return 0, cerr(CodeBadRequest, "路径模板 ID 与 payload 不一致")
	}
	row, found, err := s.store.getParams(ctx, ConfigTrackV3)
	if err != nil {
		return 0, err
	}
	var root map[string]any
	if found {
		root, err = decodeDynamicObject(row.Payload)
	} else {
		root, err = decodeDynamicObject(paramsDefaultsV3JSON)
	}
	if err != nil {
		return 0, err
	}
	if err := applyV3GenerationDefaults(root); err != nil {
		return 0, err
	}
	if err := validateV3UserPayload(root); err != nil {
		return 0, cerr(CodeBadRequest, "V3 配置校验失败: "+err.Error())
	}
	server := root["server"].(map[string]any)
	rawTemplates := server["templates"].([]any)
	nextVersion := int64(1)
	for _, rawTemplate := range rawTemplates {
		current := rawTemplate.(map[string]any)
		if current["id"] == templateID {
			nextVersion, _ = positiveInt64(current["version"])
			nextVersion++
			break
		}
	}
	template["id"] = templateID
	template["version"] = nextVersion
	if err := validateV3Templates([]any{template}); err != nil {
		return 0, cerr(CodeBadRequest, err.Error())
	}
	updated := false
	for index, rawTemplate := range rawTemplates {
		if rawTemplate.(map[string]any)["id"] == templateID {
			rawTemplates[index] = template
			updated = true
			break
		}
	}
	if !updated {
		rawTemplates = append(rawTemplates, template)
	}
	server["templates"] = rawTemplates
	updatedPayload, err := json.Marshal(root)
	if err != nil {
		return 0, err
	}
	return s.putParams(ctx, updatedPayload, actor, baseVersion, "template_update", " template_id="+templateID, ConfigTrackV3)
}

func (s *Server) DeleteV3Template(ctx context.Context, templateID, actor string, baseVersion int64) (int64, error) {
	if !v3TemplateIDPattern.MatchString(templateID) {
		return 0, cerr(CodeBadRequest, "模板 ID 非法")
	}
	row, found, err := s.store.getParams(ctx, ConfigTrackV3)
	if err != nil {
		return 0, err
	}
	if !found {
		return 0, &codedError{code: CodeNoParams, msg: "本配置轨道尚未配置参数,请先保存", track: ConfigTrackV3}
	}
	root, err := decodeDynamicObject(row.Payload)
	if err != nil {
		return 0, err
	}
	server := root["server"].(map[string]any)
	rawTemplates, ok := server["templates"].([]any)
	if !ok {
		return 0, cerr(CodeBadRequest, "V3 配置模板非法")
	}
	kept := make([]any, 0, len(rawTemplates))
	removed := false
	for _, rawTemplate := range rawTemplates {
		template, ok := rawTemplate.(map[string]any)
		if ok && template["id"] == templateID {
			removed = true
			continue
		}
		kept = append(kept, rawTemplate)
	}
	if !removed {
		return 0, cerr(CodeTemplateInvalid, "所选模板不存在")
	}
	server["templates"] = kept
	updatedPayload, err := json.Marshal(root)
	if err != nil {
		return 0, err
	}
	return s.putParams(ctx, updatedPayload, actor, baseVersion, "template_delete", " template_id="+templateID, ConfigTrackV3)
}

func validateV3TemplateQuery(query, templateID string) error {
	switch query {
	case "":
		if templateID != "" {
			return fmt.Errorf("template_id 只能配合 template_query=detail")
		}
	case "summaries":
		if templateID != "" {
			return fmt.Errorf("模板摘要查询不得携带 template_id")
		}
	case "detail":
		if !v3TemplateIDPattern.MatchString(templateID) {
			return fmt.Errorf("模板详情查询须携带合法 template_id")
		}
	default:
		return fmt.Errorf("V3 template_query 仅支持 summaries 或 detail")
	}
	return nil
}
