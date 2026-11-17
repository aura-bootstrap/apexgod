package core

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
)

func TestV3TemplateCatalogVersioningProjectionAndRollback(t *testing.T) {
	s := newParamsTrackServer(t)
	ctx := context.Background()
	initial := json.RawMessage(`{
		"server":{
			"allowed_resolutions":["768P","2K"],
			"templates":[{"id":"portrait-1","version":2,"name":"正脸模板","visual_requirement":"原始画面","camera_requirement":"原始运镜","dialogue_text":"原始台词"}]
		}
	}`)
	version, err := s.PutParams(ctx, initial, "admin", 0, ConfigTrackV3)
	if err != nil || version != 1 {
		t.Fatalf("初始配置保存失败: version=%d err=%v", version, err)
	}

	_, summaries, err := s.V3TemplateSummaries(ctx, 0)
	if err != nil || !reflect.DeepEqual(summaries, []V3TemplateSummary{{ID: "portrait-1", Version: 2, Name: "正脸模板"}}) {
		t.Fatalf("摘要错误: %+v err=%v", summaries, err)
	}
	_, detail, err := s.V3TemplateDetail(ctx, 1, "portrait-1")
	if err != nil || detail.CameraRequirement != "原始运镜" || detail.DialogueText != "原始台词" {
		t.Fatalf("历史详情错误: %+v err=%v", detail, err)
	}

	version, err = s.PutV3Template(ctx, "portrait-1", json.RawMessage(`{
		"id":"portrait-1","name":"正脸模板二版","visual_requirement":"新画面",
		"camera_requirement":"新运镜","dialogue_text":"新台词"
	}`), "admin", 1)
	if err != nil || version != 2 {
		t.Fatalf("模板编辑应生成配置 v2: version=%d err=%v", version, err)
	}
	_, detail, err = s.V3TemplateDetail(ctx, 2, "portrait-1")
	if err != nil || detail.Version != 3 || detail.Name != "正脸模板二版" {
		t.Fatalf("模板版本应独立递增: %+v err=%v", detail, err)
	}
	_, oldDetail, err := s.V3TemplateDetail(ctx, 1, "portrait-1")
	if err != nil || oldDetail.Version != 2 || oldDetail.Name != "正脸模板" {
		t.Fatalf("历史模板快照被修改: %+v err=%v", oldDetail, err)
	}

	row, found, err := s.store.getParams(ctx, ConfigTrackV3)
	if err != nil || !found {
		t.Fatalf("读取原始配置失败: found=%v err=%v", found, err)
	}
	gen, present, err := generationDomainPayload(row.Payload)
	if err != nil || !present {
		t.Fatalf("统一存储行缺 generation 域: present=%v err=%v", present, err)
	}
	client, err := V3ClientParams(&ParamsRow{Version: row.Version, Payload: gen})
	if err != nil || !reflect.DeepEqual(client["templates"], []string{"portrait-1"}) {
		t.Fatalf("用户投影必须只含模板 ID: %+v err=%v", client["templates"], err)
	}
	projected := map[string]any{
		"server": map[string]any{
			"templates":           client["templates"],
			"allowed_resolutions": []string{"768P"},
		},
	}
	projectedRaw, _ := json.Marshal(projected)
	version, err = s.PutParams(ctx, projectedRaw, "admin", 2, ConfigTrackV3)
	if err != nil || version != 3 {
		t.Fatalf("ID 投影保存失败: version=%d err=%v", version, err)
	}
	_, detail, err = s.V3TemplateDetail(ctx, 3, "portrait-1")
	if err != nil || detail.Name != "正脸模板二版" || detail.VisualRequirement != "新画面" {
		t.Fatalf("ID 保存必须补全服务端模板: %+v err=%v", detail, err)
	}

	version, err = s.RollbackParams(ctx, 1, "rollback", ConfigTrackV3)
	if err != nil || version != 4 {
		t.Fatalf("回滚失败: version=%d err=%v", version, err)
	}
	_, detail, err = s.V3TemplateDetail(ctx, 0, "portrait-1")
	if err != nil || detail.Version != 2 || detail.Name != "正脸模板" || detail.CameraRequirement != "原始运镜" {
		t.Fatalf("回滚必须恢复完整模板: %+v err=%v", detail, err)
	}
	if _, err := s.PutV3Template(ctx, "portrait-1", json.RawMessage(`{"name":"冲突"}`), "admin", 1); err == nil {
		t.Fatal("过期 base_version 不得覆盖新配置")
	}

	version, err = s.DeleteV3Template(ctx, "portrait-1", "admin", 4)
	if err != nil || version != 5 {
		t.Fatalf("删除模板失败: version=%d err=%v", version, err)
	}
	_, summaries, err = s.V3TemplateSummaries(ctx, 0)
	if err != nil || len(summaries) != 0 {
		t.Fatalf("删除后摘要应为空: %+v err=%v", summaries, err)
	}
	_, detail, err = s.V3TemplateDetail(ctx, 4, "portrait-1")
	if err != nil || detail.Name != "正脸模板" {
		t.Fatalf("删除不得改历史快照: %+v err=%v", detail, err)
	}
}

func TestV3TemplateSummariesPageSlicesLargeCatalogAndClampsDeletedPage(t *testing.T) {
	s := newParamsTrackServer(t)
	ctx := context.Background()
	templates := make([]any, 0, 123)
	for index := 1; index <= 123; index++ {
		id := fmt.Sprintf("template-%03d", index)
		templates = append(templates, map[string]any{
			"id": id, "version": 1, "name": "模板 " + id,
			"visual_requirement": "画面", "camera_requirement": "运镜", "dialogue_text": "台词",
		})
	}
	payload, _ := json.Marshal(map[string]any{"server": map[string]any{"templates": templates}})
	if _, err := s.PutParams(ctx, payload, "admin", 0, ConfigTrackV3); err != nil {
		t.Fatal(err)
	}
	_, legacy, err := s.V3TemplateSummaries(ctx, 0)
	if err != nil || len(legacy) != 123 {
		t.Fatalf("旧管理端完整摘要兼容性破坏: len=%d err=%v", len(legacy), err)
	}
	_, page, err := s.V3TemplateSummariesPage(ctx, 0, 2, 50)
	if err != nil || page.Page != 2 || page.PageSize != 50 || page.Total != 123 || page.TotalPages != 3 ||
		len(page.Templates) != 50 || page.Templates[0].ID != "template-051" || page.Templates[49].ID != "template-100" {
		t.Fatalf("第二页摘要错误: %+v err=%v", page, err)
	}
	_, page, err = s.V3TemplateSummariesPage(ctx, 0, 99, 50)
	if err != nil || page.Page != 3 || len(page.Templates) != 23 ||
		page.Templates[0].ID != "template-101" || page.Templates[22].ID != "template-123" {
		t.Fatalf("超出末页应收敛到最后一页: %+v err=%v", page, err)
	}
	if _, _, err := s.V3TemplateSummariesPage(ctx, 0, 0, 50); err == nil {
		t.Fatal("页码零值应拒绝")
	}
	if _, _, err := s.V3TemplateSummariesPage(ctx, 0, 1, 101); err == nil {
		t.Fatal("超大分页应拒绝")
	}
}
