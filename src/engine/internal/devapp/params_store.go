package devapp

// 本地参数库门面:开发版把服务端参数库的角色就地实现,任务出片参数只从这里取。
//
// 当前参数 = config_history 最新版本(不另立 current 表,磁盘/历史断口问题自然消失);
// 锁定线 = param_locks 里的只读快照,按客户端版本路由,语义与服务端 V2 轨逐条一致。
// 全程零远端。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"

	"fengshen-slicer/engine/internal/dev/config"
	"fengshen-slicer/engine/internal/dev/paramlock"
)

func coreFromConfig(c *config.Config) *config.CoreProfile {
	return &config.CoreProfile{
		Master: c.Master, Dedup: c.Dedup, Overlay: c.Overlay,
		Encoding: c.Encoding, Spec: c.Spec, Concurrency: c.Concurrency,
	}
}

// coreFromPayload 参数库 payload → CoreProfile；本地旧快照先迁移读取副本，物理存储不变。
func coreFromPayload(payload []byte) (*config.CoreProfile, error) {
	payload, _, err := config.MigrateLegacyClipJSON(payload)
	if err != nil {
		return nil, err
	}
	if err := config.RequireFullSchema(payload); err != nil {
		return nil, err
	}
	var c config.Config
	if err := config.DecodeStrict(payload, &c); err != nil {
		return nil, err
	}
	return coreFromConfig(&c), nil
}

// currentParams 参数库当前版本;无历史时以本地内置默认起步(version=0)。
func (s *server) currentParams() (*config.Config, int64, error) {
	if s.taskDB == nil {
		return config.Default(), 0, nil
	}
	v, err := s.taskDB.LatestConfigVersion()
	if err != nil {
		return nil, 0, err
	}
	if v == 0 {
		return config.Default(), 0, nil
	}
	payload, ok, err := s.taskDB.GetConfigHistory(v)
	if err != nil {
		return nil, 0, err
	}
	if !ok {
		return config.Default(), 0, nil
	}
	raw, _, err := config.MigrateLegacyClipJSON([]byte(payload))
	if err != nil {
		return nil, v, fmt.Errorf("参数库 v%d 解析失败: %v", v, err)
	}
	if err := config.RequireFullSchema(raw); err != nil {
		return nil, v, fmt.Errorf("参数库 v%d 不符合当前 Schema: %v", v, err)
	}
	var c config.Config
	if err := config.DecodeStrict(raw, &c); err != nil {
		return nil, v, fmt.Errorf("参数库 v%d 解析失败: %v", v, err)
	}
	return &c, v, nil
}

// paramsForClient 按锁定线路由取运行参数。命中锁定线即读其只读快照;
// 索引在而快照缺失时回退当前参数并记告警(与服务端 V2 轨一致,不 fail-closed)。
func (s *server) paramsForClient(clientVer string) (*config.CoreProfile, int64, error) {
	if s.taskDB != nil {
		locks, err := s.taskDB.ListParamLocks()
		if err != nil {
			return nil, 0, err
		}
		if id, ok := paramlock.PickLock(locks, clientVer); ok {
			entry, payload, found, gerr := s.taskDB.GetParamLock(id)
			if gerr != nil {
				return nil, 0, gerr
			}
			if found {
				core, cerr := coreFromPayload([]byte(payload))
				if cerr != nil {
					return nil, 0, fmt.Errorf("锁定配置 %d 解析失败: %v", id, cerr)
				}
				return core, entry.Version, nil
			}
			s.logWarn(fmt.Sprintf("锁定配置 %d 索引存在但快照缺失,回退当前参数 client=%s", id, clientVer))
		}
	}
	c, v, err := s.currentParams()
	if err != nil {
		return nil, 0, err
	}
	return coreFromConfig(c), v, nil
}

func normalizedParamsJSON(payload []byte) ([]byte, error) {
	payload, _, err := config.MigrateLegacyClipJSON(payload)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("参数 JSON 含多余内容")
	}
	return json.Marshal(value)
}

// saveParams 追加参数版本;旧 Schema 当前值先迁移读取副本再比较，避免等值配置重复追加。
func (s *server) saveParams(payload []byte) (int64, error) {
	if s.taskDB == nil {
		return 0, fmt.Errorf("任务库不可用,无法保存参数版本")
	}
	normalizedPayload, err := normalizedParamsJSON(payload)
	if err != nil {
		return 0, err
	}
	latest, err := s.taskDB.LatestConfigVersion()
	if err != nil {
		return 0, err
	}
	if latest > 0 {
		prev, ok, gerr := s.taskDB.GetConfigHistory(latest)
		if gerr != nil {
			return 0, gerr
		}
		if ok {
			prevNormalized, merr := normalizedParamsJSON([]byte(prev))
			if merr != nil {
				return 0, merr
			}
			if bytes.Equal(prevNormalized, normalizedPayload) {
				return latest, nil
			}
		}
	}
	return s.taskDB.AddConfigHistory(string(payload))
}
