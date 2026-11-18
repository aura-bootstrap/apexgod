import 'package:flutter/material.dart';

import '../theme.dart';

/// 自动保存相位:页头显示『自动保存…/保存失败』,saved 不播报;版本页据 saved 跳变刷新历史。
enum SavePhase { idle, saving, saved, failed }

/// 自动保存状态文本(页头右侧):saving=『自动保存…』、failed=『● 保存失败』;
/// saved 不播报(自动保存是默认行为),当前版本徽标见版本管理页。
class SaveStateText extends StatelessWidget {
  final SavePhase phase;
  final bool onBanner;
  const SaveStateText({
    super.key,
    required this.phase,
    this.onBanner = false,
  });

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    final (text, color) = switch (phase) {
      SavePhase.saving => ('自动保存…', t.dim),
      SavePhase.failed => ('● 保存失败', t.danger),
      SavePhase.saved || SavePhase.idle => ('', t.faint),
    };
    if (text.isEmpty) return const SizedBox.shrink();
    final failed = phase == SavePhase.failed;
    final label = Text(
      text,
      style: TextStyle(
        fontSize: 12,
        fontWeight: FontWeight.w600,
        color: onBanner ? (failed ? t.danger : t.dim) : color,
      ),
    );
    if (!onBanner) {
      return Padding(padding: const EdgeInsets.only(top: 4), child: label);
    }
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 11, vertical: 5),
      decoration: BoxDecoration(
        color: failed ? t.dangerSoft : t.surface,
        border: failed
            ? null
            : Border.all(color: Color.lerp(t.primarySoft, t.primary, 0.10)!),
        borderRadius: BorderRadius.circular(999),
      ),
      child: label,
    );
  }
}