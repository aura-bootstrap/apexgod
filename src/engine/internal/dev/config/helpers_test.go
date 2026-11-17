package config

// hasField 供内部测试包各文件共用(config_test.go 已迁外部包,另有同名副本)。
func hasField(errs []FieldError, field string) bool {
	for _, err := range errs {
		if err.Field == field {
			return true
		}
	}
	return false
}