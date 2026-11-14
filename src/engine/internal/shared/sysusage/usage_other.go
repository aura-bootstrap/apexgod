//go:build !windows

// Package sysusage 整机资源占用采样;非 Windows 暂无采样实现。
package sysusage

// Usage 为整机平均值;非 Windows 各项恒零。
type Usage struct {
	CPU       float64
	GPU       float64
	Memory    float64
	Processes int
}

type Sampler struct{}

func New() *Sampler { return &Sampler{} }

func (s *Sampler) Sample() Usage { return Usage{} }

func DescendantPIDs(root uint32) map[uint32]bool { return map[uint32]bool{} }