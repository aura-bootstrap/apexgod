import 'package:flutter/material.dart';

import '../app_state.dart';
import '../models.dart';
import '../responsive.dart';
import '../theme.dart';
import '../widgets/param_field.dart';

/// 通用配置页:页头(标题/副标题)+ 分组卡片 + 响应式字段网格。
/// 无保存/重置按钮——任一改动经 AppState 防抖 1s 自动落盘(FR-6/FR-8,
/// 自动保存态见底部状态栏)。「项目」相关字段不在此——由任务向导按任务录入。
class ConfigPageView extends StatelessWidget {
  final AppState state;
  final ConfigPage page;
  const ConfigPageView({super.key, required this.state, required this.page});

  @override
  Widget build(BuildContext context) {
    final p = page;
    final st = state;
    final t = context.tokens;
    // 内部版:全部参数面板可调(含 concat/clip/params 核心组),无只读页
    return CenteredContent(
      child: ListView(
        padding: const EdgeInsets.fromLTRB(28, 24, 28, 24),
        children: [
          Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Expanded(
              child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                Text(p.title,
                    style: TextStyle(
                        fontSize: 21, fontWeight: FontWeight.w700, color: t.ink)),
                const SizedBox(height: 4),
                Text(p.subtitle,
                    style: TextStyle(fontSize: 12.5, color: t.dim)),
              ]),
            ),
          ]),
          const SizedBox(height: 18),
          if (p.navId == 'encode') ...[
            _FFmpegStatus(state: st),
            const SizedBox(height: 16),
          ],
          for (final g in p.groups) ...[
            _GroupCard(group: g, state: st),
            const SizedBox(height: 16),
          ],
        ],
      ),
    );
  }
}

class _GroupCard extends StatelessWidget {
  final FieldGroup group;
  final AppState state;
  const _GroupCard({required this.group, required this.state});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return Card(
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Padding(
          padding: const EdgeInsets.fromLTRB(20, 15, 20, 13),
          child: Row(children: [
            Text(group.title,
                style: TextStyle(
                    fontSize: 14, fontWeight: FontWeight.w700, color: t.ink)),
            const SizedBox(width: 10),
            // Flexible + ellipsis:窄窗口下卡头说明文字不再顶出右侧(溢出修复)
            Flexible(
              child: Text(group.caption,
                  style: TextStyle(fontSize: 12, color: t.faint),
                  overflow: TextOverflow.ellipsis),
            ),
          ]),
        ),
        const Divider(indent: 0),
        Padding(
          padding: const EdgeInsets.fromLTRB(20, 18, 20, 20),
          child: LayoutBuilder(builder: (context, c) {
            final cols = Responsive.fieldColumns(c.maxWidth);
            final gap = 36.0;
            final w = (c.maxWidth - gap * (cols - 1)) / cols;
            return Wrap(
              spacing: gap,
              runSpacing: 20,
              children: [
                for (final def in group.fields)
                  Builder(builder: (context) {
                    final bandOff = (group.title == '颜色库' ||
                            group.title == '文案库') &&
                        getPath(state.config, 'params.band_enable') == false;
                    final concOff = (group.title == '任务调度' ||
                            group.title == 'FFmpeg 线程') &&
                        getPath(state.config, 'concurrency.auto_concurrency') ==
                            true;
                    final encOff = (group.title == '编码器' ||
                            group.title == 'GPU 色彩流水线') &&
                        getPath(state.config, 'encode.auto_encode') == true;
                    final disabled = bandOff || concOff || encOff;
                    final ctl = buildFieldControl(
                      def: def,
                      value: def.rangeMaxKey == null
                          ? getPath(state.config, def.key)
                          : {
                              'min': getPath(state.config, def.key),
                              'max': getPath(state.config, def.rangeMaxKey!),
                            },
                      onChanged: (key, value) {
                        if (def.rangeMaxKey != null && value is Map) {
                          final lo = asDouble(value['min']);
                          final hi = asDouble(value['max']);
                          if (lo == null || hi == null) return;
                          state.editConfig(
                              def.key, def.rangeInteger ? lo.round() : lo);
                          state.editConfig(def.rangeMaxKey!,
                              def.rangeInteger ? hi.round() : hi);
                        } else {
                          state.editConfig(key, value);
                        }
                      },
                    );
                    return SizedBox(
                      width: w,
                      child: disabled
                          ? IgnorePointer(
                              child: Opacity(opacity: 0.45, child: ctl))
                          : ctl,
                    );
                  }),
              ],
            );
          }),
        ),
      ]),
    );
  }
}

/// 编码页扩展:ffmpeg 内置状态徽标(ffmpeg 随安装包内置,无下载入口)。
class _FFmpegStatus extends StatelessWidget {
  final AppState state;
  const _FFmpegStatus({required this.state});

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final ok = state.ffmpegReady;
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(16),
        child: Row(children: [
          Container(
            padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 5),
            decoration: BoxDecoration(
              color: ok ? t.successSoft : t.dangerSoft,
              borderRadius: BorderRadius.circular(99),
            ),
            child: Row(mainAxisSize: MainAxisSize.min, children: [
              Icon(ok ? Icons.check_circle : Icons.error_outline,
                  size: 13, color: ok ? t.success : t.danger),
              const SizedBox(width: 5),
              Text(ok ? 'ffmpeg 内置就绪' : 'ffmpeg 未就绪',
                  style: TextStyle(
                      fontSize: 11.5,
                      fontWeight: FontWeight.w700,
                      color: ok ? t.success : t.danger)),
            ]),
          ),
          const SizedBox(width: 10),
          Expanded(
            child: Text(
                ok ? state.ffmpegInfo : '${state.ffmpegInfo}(请重新安装或检查 bin 目录)',
                style: TextStyle(fontSize: 11.5, color: t.faint),
                overflow: TextOverflow.ellipsis),
          ),
        ]),
      ),
    );
  }
}
