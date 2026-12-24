package main

import "github.com/aura-bootstrap/apexgod_model_center/internal/integration"

var (
	dialectCatalogAppenders   []func([]Model) []Model
	dialectSceneProtocols     = map[string]string{}
	dialectComponentAdapters  = map[string]func(integration.ExecutionComponentRef) bool{}
	dialectGPUScenes          = map[string]bool{}
)

func dialectCatalogModel(id, name, family, purpose, invocation, runtime, consumer string, patterns, exts, deps []string) Model {
	m := Model{
		ID:          id,
		Name:        name,
		Family:      family,
		Category:    "方言转化实验",
		Purpose:     purpose,
		Invocation:  invocation,
		Runtime:     runtime,
		Optional:    true,
		Patterns:    append([]string{}, patterns...),
		Description: purpose + " 新增实验模型；未通过实验验收前可按方言实验清单单独移除。",
		Dependencies: append([]string{}, deps...),
		Components:  append([]string{}, patterns...),
		AllowedExtensions: append([]string{}, exts...),
		RecognitionRules:  append([]string{}, patterns...),
		Consumer:          consumer,
		IdentityNote:      "型号未确认；规则匹配不是内容认证或推理验证。",
	}
	return m
}

func dialectExtraModelCount() int {
	n := 0
	for _, fn := range dialectCatalogAppenders {
		n += len(fn(nil))
	}
	return n
}
