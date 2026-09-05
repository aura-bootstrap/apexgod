import 'dart:convert';

import 'package:flutter/material.dart';

import '../api.dart';
import '../state.dart';
import '../theme.dart';
import '../widgets/top_toast.dart';

/// 全量参考配置(与 dev_client config.Default() 出厂值一致,远端保留全配置)。
/// 首配/重建时点「插入参考配置」填入编辑器,按需改后保存。
/// 其中 concat/clip/params 为核心秘方(下发时按授权码收窄区间水印);
/// encode/colors/texts 随全配置下发(user_client 界面开启的节以本地为准);
/// 顶层任务字段与 env 为机器/任务范畴,客户端忽略不并。
const kReferenceConfig = r'''
{
  "project": "传奇捕蟹王：从被岳父赶下船开始",
  "src_dir": "W:\\localhost\\video_workflow\\传奇捕蟹王：从被岳父赶下船开始",
  "out_dir": "",
  "episode_regex": "^第(\\d+)集\\.mp4$",
  "episode_files": null,
  "out_name": "捕蟹王-{task}-{seq:03d}.mp4",
  "versions_per_process": 30,
  "workers": 3,
  "concat": {
    "target_length": 900,
    "detect_window": 120,
    "sample_fps": 2,
    "hash_size": 8,
    "hamming_max": 10,
    "min_overlap": 1
  },
  "clip": {
    "mode": "full",
    "target_min": 600,
    "target_max": 720,
    "head_trim_max": 1.5,
    "shuffle_segments": { "min": 6, "max": 12 }
  },
  "encode": {
    "codec": "h264_nvenc",
    "preset": "p6",
    "bitrate": "4000k",
    "maxrate": "4500k",
    "bufsize": "8000k",
    "audio_bitrate": "128k",
    "audio_sample_rate": 44100,
    "timeout": 1800,
    "min_size_mb": 5
  },
  "params": {
    "pixel_shift": { "min": 10, "max": 18 },
    "scale_jitter": 0.05,
    "fps_choices": ["23.8", "24.5", "25.5", "26.3", "27.5", "28.7", "29.2", "29.8"],
    "eq_jitter": 0.02,
    "hue_max": 1.5,
    "hue_prob": 0.7,
    "color_temp_prob": 0.4,
    "ct_temperature": { "min": 3000, "max": 8000 },
    "ct_mix": { "min": 0.3, "max": 0.7 },
    "noise_prob": 0.7,
    "rotate_max": 0.3,
    "rotate_prob": 0.7,
    "bar_alpha": { "min": 0.05, "max": 0.12 },
    "bar_height": { "min": 12, "max": 18 },
    "bar_width": { "min": 100, "max": 100 },
    "top_font_size": { "min": 12, "max": 16 },
    "scroll_font_size": { "min": 13, "max": 17 },
    "scroll_speed": { "min": 100, "max": 180 },
    "atempo_jitter": 0.001,
    "audio_gain": { "min": -2, "max": 3 },
    "crf_choices": [27, 28],
    "declared_duration": { "min": 10800, "max": 25200 },
    "curves_enable": true,
    "curves_y0": { "min": 0.001, "max": 0.1 },
    "curves_mid": { "min": 0.4, "max": 0.6 },
    "curves_y1": { "min": 0.9, "max": 0.999 },
    "vibrance": { "min": -0.5, "max": 0.5 },
    "colorbalance_enable": true,
    "colorbalance_strength": { "min": 0.3, "max": 0.8 }
  },
  "colors": {
    "bar": ["0x00FF00", "0x33FF33", "0x00DD00", "0x22FF22", "0x00CC00", "0x44FF44"],
    "top_font": ["white", "0xFFFFAA", "0xAAFFAA", "0xAAAAFF", "0xFFCCAA", "0xFFAAFF"]
  },
  "texts": {
    "top": [
      "[爆] 高能名场面", "[对] 经典台词", "[荐] 年度最佳",
      "[笑] 笑到肚子疼", "[泪] 眼泪止不住", "[必] 千万别错过",
      "[刷] 值得N刷", "[神] 神级反转", "[满] 满分推荐",
      "[演] 全员在线", "[赞] 太好看了", "[藏] 建议收藏",
      "高能名场面即将来袭", "神仙阵容！全员演技在线", "年度最佳实至名归"
    ],
    "scroll": [
      "谁懂啊！这段看的我眼泪止不住地流", "高能名场面即将来袭",
      "神仙阵容！全员演技在线", "这才是真正的神剧", "每一集都在破防",
      "编剧你是懂观众的", "经典台词句句扎心", "看完彻底睡不着了",
      "这部剧值得N刷", "演技炸裂全场", "神仙选角太绝了",
      "全员下线预警", "这个反转我看懵了", "年度最佳实至名归", "细节控狂喜"
    ]
  },
  "env": {
    "font": "C:\\Windows\\Fonts\\msyh.ttc",
    "proxy": "http://127.0.0.1:7897",
    "ffmpeg_url": "https://github.com/BtbN/FFmpeg-Builds/releases/download/autobuild-2025-09-30-13-19/ffmpeg-n8.0-16-gd8605a6b55-win64-gpl-8.0.zip",
    "temp_root": "workspace"
  }
}
''';

/// 参数管理页:查看当前版本 payload;JSON 编辑器更新(本地语法校验,
/// 服务端再校验结构);更新写审计(actor=当前登录用户名)。
/// 乐观锁:保存回传加载时的版本(base_version),被他人改过 → CONFLICT,提示刷新重试。
class ParamsPage extends StatefulWidget {
  final AdminState state;
  const ParamsPage({super.key, required this.state});

  @override
  State<ParamsPage> createState() => _ParamsPageState();
}

class _ParamsPageState extends State<ParamsPage> {
  final _editor = TextEditingController();
  int _version = 0;
  bool _loading = true;
  bool _busy = false;
  bool _dirty = false;
  // 加载失败(非 NO_PARAMS)时禁存:此时 _version 不可信(0 会被当作首配),
  // 放任保存会把线上参数整个覆盖成编辑器里的残留内容(审计发现)。
  bool _loadFailed = false;
  String _error = '';

  AdminState get st => widget.state;

  @override
  void initState() {
    super.initState();
    st.addListener(_onProject);
    _load();
  }

  @override
  void dispose() {
    st.removeListener(_onProject);
    _editor.dispose();
    super.dispose();
  }

  void _onProject() {
    if (mounted) _load();
  }

  Future<void> _load() async {
    if (st.project.isEmpty) {
      // 项目清单未就绪(加载失败等):不得无限转圈(_loading 初值 true),
      // 失败原因由 projectsError 条展示并可重试(审计发现)
      if (_loading && mounted) setState(() => _loading = false);
      return;
    }
    setState(() {
      _loading = true;
      _error = '';
      _loadFailed = false;
    });
    try {
      final (v, payload) = await st.api.params(st.project);
      if (!mounted) return;
      setState(() {
        _version = v;
        _editor.text = _pretty(payload);
        _dirty = false;
      });
    } on ApiException catch (e) {
      if (!st.handleUnauthorized(e) && mounted) {
        setState(() {
          if (e.code == 'NO_PARAMS') {
            // 合法首配态:版本 0 + 空模板,允许保存建立第一版
            _version = 0;
            _editor.text = '';
            _dirty = false;
          } else {
            _error = e.message;
            _loadFailed = true;
          }
        });
      }
    } finally {
      if (mounted) setState(() => _loading = false);
    }
  }

  String _pretty(String raw) {
    try {
      return const JsonEncoder.withIndent('  ').convert(jsonDecode(raw));
    } catch (_) {
      return raw;
    }
  }

  /// 本地语法校验:必须是合法 JSON 且为 object。
  Map<String, dynamic>? _parse() {
    try {
      final v = jsonDecode(_editor.text);
      if (v is Map<String, dynamic>) return v;
      if (v is Map) return v.cast<String, dynamic>();
      return null;
    } catch (_) {
      return null;
    }
  }

  Future<void> _save() async {
    if (_loadFailed) {
      setState(() => _error = '参数加载失败,禁止保存(防止覆盖线上版本);请先「重新加载」');
      return;
    }
    final payload = _parse();
    if (payload == null) {
      setState(() => _error = 'JSON 语法错误或顶层不是 object,未提交');
      return;
    }
    setState(() {
      _busy = true;
      _error = '';
    });
    try {
      final v =
          await st.api.putParams(st.project, payload, baseVersion: _version);
      if (!mounted) return;
      setState(() {
        _version = v;
        _dirty = false;
        _editor.text = _pretty(_editor.text);
      });
      TopToast.show(context, '参数已更新到版本 $v(已写审计,客户端下次运行生效)');
    } on ApiException catch (e) {
      if (st.handleUnauthorized(e)) return;
      if (!mounted) return;
      setState(() => _error = e.conflict
          ? e.message // 「参数已被他人修改(当前版本 N),请刷新后重试」→ 点右上「重新加载」
          : '${e.code.isEmpty ? '' : '[${e.code}] '}${e.message}');
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return ListView(
      padding: const EdgeInsets.fromLTRB(24, 20, 24, 24),
      children: [
        Row(children: [
          Text('核心参数',
              style: TextStyle(
                  fontSize: 21, fontWeight: FontWeight.w700, color: t.ink)),
          const SizedBox(width: 12),
          if (_version > 0)
            Container(
              padding: const EdgeInsets.symmetric(horizontal: 9, vertical: 3),
              decoration: BoxDecoration(
                  color: t.primarySoft,
                  borderRadius: BorderRadius.circular(99)),
              child: Text('版本 $_version',
                  style: TextStyle(
                      fontSize: 11,
                      fontWeight: FontWeight.w700,
                      color: t.primaryInk)),
            ),
          const Spacer(),
          OutlinedButton.icon(
            onPressed: _loading ? null : _load,
            icon: const Icon(Icons.refresh, size: 15),
            label: const Text('重新加载'),
          ),
          const SizedBox(width: 10),
          OutlinedButton.icon(
            onPressed: _loading || _busy
                ? null
                : () => setState(() {
                      _editor.text = _pretty(kReferenceConfig);
                      _dirty = true;
                      _error = '';
                    }),
            icon: const Icon(Icons.auto_fix_high, size: 15),
            label: const Text('插入参考配置'),
          ),
          const SizedBox(width: 10),
          FilledButton.icon(
            onPressed: _busy || _loading || !_dirty || _loadFailed ? null : _save,
            icon: const Icon(Icons.save, size: 15),
            label: const Text('保存新版本'),
          ),
        ]),
        const SizedBox(height: 6),
        Text('项目 ${st.project} · 更新立即生效于下一次 verify-task;每次保存写一条审计(params_update)',
            style: TextStyle(fontSize: 12, color: t.dim)),
        const SizedBox(height: 14),
        // 项目清单加载失败:可见 + 可重试(否则 project 为空时页面静默停转,误判为无项目)
        if (st.projectsError != null)
          Container(
            margin: const EdgeInsets.only(bottom: 12),
            padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 9),
            decoration: BoxDecoration(
                color: t.dangerSoft, borderRadius: BorderRadius.circular(8)),
            child: Row(children: [
              Expanded(
                child: Text('项目清单加载失败: ${st.projectsError}',
                    style: TextStyle(fontSize: 12.5, color: t.danger)),
              ),
              TextButton(
                onPressed: st.retryProjects,
                child: const Text('重试'),
              ),
            ]),
          ),
        if (_error.isNotEmpty)
          Container(
            margin: const EdgeInsets.only(bottom: 12),
            padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 9),
            decoration: BoxDecoration(
                color: t.dangerSoft, borderRadius: BorderRadius.circular(8)),
            child: Text(_error, style: TextStyle(fontSize: 12.5, color: t.danger)),
          ),
        if (_loading)
          const Padding(
              padding: EdgeInsets.all(40),
              child: Center(child: CircularProgressIndicator()))
        else
          Card(
            child: Padding(
              padding: const EdgeInsets.all(12),
              child: TextField(
                controller: _editor,
                maxLines: null,
                minLines: 18,
                style: TextStyle(
                    fontSize: 12.5, fontFamily: AppConst.fontMono, color: t.ink),
                decoration: const InputDecoration(
                  border: InputBorder.none,
                  hintText: '全量配置 JSON;可点右上「插入参考配置」填入出厂值',
                ),
                onChanged: (_) => setState(() {
                  _dirty = true;
                  _error = '';
                }),
              ),
            ),
          ),
      ],
    );
  }
}
