// Package project 项目插件注册表:project → Strategy。新增项目 = 加一个
// <name>.go 实现 core.Strategy 并在此注册一行(需求 9.5,不改共用内核)。
package project

import (
	"fmt"
	"sort"

	"fengshen-slicer/cardserver/internal/core"
)

var strategies = map[string]core.Strategy{
	"fengshen": Fengshen{},
}

// GetStrategy 按项目号取插件;未注册返回错误(映射 PROJECT_UNKNOWN)。
func GetStrategy(project string) (core.Strategy, error) {
	st, ok := strategies[project]
	if !ok {
		return nil, fmt.Errorf("unknown project %q", project)
	}
	return st, nil
}

// ListProjects 返回已注册项目号(排序稳定,供 GET /admin/projects)。
func ListProjects() []string {
	out := make([]string, 0, len(strategies))
	for k := range strategies {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
