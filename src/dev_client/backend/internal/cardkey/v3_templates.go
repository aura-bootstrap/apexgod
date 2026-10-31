package cardkey

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

type V3TemplateCache struct {
	guard        *Guard
	path         string
	mu           sync.Mutex
	paramVersion int64
	summaries    []V3TemplateSummary
	details      map[string]V3TextTemplate
}

type v3TemplateCacheFile struct {
	ParamVersion int64               `json:"param_version"`
	Summaries    []V3TemplateSummary `json:"summaries"`
	Details      []V3TextTemplate    `json:"details"`
}

func OpenV3TemplateCache(guard *Guard, path string) *V3TemplateCache {
	cache := &V3TemplateCache{guard: guard, path: path, details: make(map[string]V3TextTemplate)}
	raw, err := os.ReadFile(path)
	if err != nil {
		return cache
	}
	var stored v3TemplateCacheFile
	if json.Unmarshal(raw, &stored) != nil || stored.ParamVersion < 1 {
		return cache
	}
	summaryPayload, err := json.Marshal(map[string]any{"contract_version": V3ContractVersion, "templates": stored.Summaries})
	if err != nil {
		return cache
	}
	summaries, err := decodeV3TemplateSummaries(summaryPayload)
	if err != nil || validateV3TemplatesForClient(stored.Details) != nil {
		return cache
	}
	cache.paramVersion = stored.ParamVersion
	cache.summaries = summaries
	byID := make(map[string]V3TemplateSummary, len(summaries))
	for _, summary := range summaries {
		byID[summary.ID] = summary
	}
	for _, detail := range stored.Details {
		summary, exists := byID[detail.ID]
		if exists && detail.Version == summary.Version && detail.Name == summary.Name {
			cache.details[detail.ID] = detail
		}
	}
	return cache
}

func (c *V3TemplateCache) Summaries(ctx context.Context, clientVersion string, config *V3Config, ref *V3ConfigRef) ([]V3TemplateSummary, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if config == nil || ref == nil || ref.Track != V3ConfigTrack || ref.ParamVersion < 1 || ref.ContractVersion != V3ContractVersion {
		return nil, fmt.Errorf("%w: 模板摘要 ConfigRef 非法", ErrV3Config)
	}
	if c.paramVersion == ref.ParamVersion && c.summaries != nil {
		return c.summaries, nil
	}
	if c.guard == nil {
		return nil, fmt.Errorf("V3 授权未配置")
	}
	plaintext, _, err := c.guard.fetchV3TemplatePayload(ctx, clientVersion, ref, "summaries", "", 0)
	if err != nil {
		return nil, err
	}
	summaries, err := decodeV3TemplateSummaries(plaintext)
	if err != nil {
		return nil, err
	}
	if err := validateV3SummarySet(config.Templates, summaries); err != nil {
		return nil, err
	}
	c.paramVersion = ref.ParamVersion
	c.summaries = summaries
	c.details = make(map[string]V3TextTemplate)
	c.writeLocked()
	return c.summaries, nil
}

func (c *V3TemplateCache) Detail(ctx context.Context, clientVersion, templateID string, ref *V3ConfigRef) (*V3TextTemplate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ref == nil || c.paramVersion != ref.ParamVersion || c.summaries == nil {
		return nil, fmt.Errorf("%w: 请先加载当前配置模板摘要", ErrV3Config)
	}
	var summary *V3TemplateSummary
	for index := range c.summaries {
		if c.summaries[index].ID == templateID {
			summary = &c.summaries[index]
			break
		}
	}
	if summary == nil {
		return nil, fmt.Errorf("%w: 模板不在当前配置中", ErrV3Config)
	}
	if detail, exists := c.details[templateID]; exists {
		copy := detail
		return &copy, nil
	}
	if c.guard == nil {
		return nil, fmt.Errorf("V3 授权未配置")
	}
	plaintext, _, err := c.guard.fetchV3TemplatePayload(ctx, clientVersion, ref, "detail", templateID, 0)
	if err != nil {
		return nil, err
	}
	detail, err := decodeV3TemplateDetail(plaintext)
	if err != nil {
		return nil, err
	}
	if detail.ID != summary.ID || detail.Version != summary.Version || detail.Name != summary.Name {
		return nil, fmt.Errorf("%w: 模板详情与摘要不一致", ErrV3Config)
	}
	c.details[templateID] = *detail
	c.writeLocked()
	copy := *detail
	return &copy, nil
}

func validateV3SummarySet(ids []string, summaries []V3TemplateSummary) error {
	if len(ids) != len(summaries) {
		return fmt.Errorf("%w: 模板摘要数量与配置不一致", ErrV3Config)
	}
	byID := make(map[string]V3TemplateSummary, len(summaries))
	for _, summary := range summaries {
		byID[summary.ID] = summary
	}
	for _, id := range ids {
		if _, exists := byID[id]; !exists {
			return fmt.Errorf("%w: 模板摘要缺少 %s", ErrV3Config, id)
		}
	}
	return nil
}

func (c *V3TemplateCache) writeLocked() {
	stored := v3TemplateCacheFile{ParamVersion: c.paramVersion, Summaries: c.summaries, Details: make([]V3TextTemplate, 0, len(c.details))}
	for _, detail := range c.details {
		stored.Details = append(stored.Details, detail)
	}
	raw, err := json.Marshal(stored)
	if err != nil || os.MkdirAll(filepath.Dir(c.path), 0o755) != nil {
		return
	}
	_ = writeFileAtomic(c.path, raw, 0o600)
}
