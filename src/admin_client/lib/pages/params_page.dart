import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../params_store.dart';
import '../state.dart';
import '../theme.dart';
import '../widgets/top_toast.dart';
import 'config_form_page.dart' show SaveStateText;

/// 参数管理页(config-zone-dual-view T4):ParamsStore 的 JSON 投影,页名「文本配置」。
/// 保留版本徽标/本地语法校验/拷贝;移除「重新加载」「保存新版本」「插入参考配置」——
/// 编辑经状态机防抖 1s 自动保存(乐观锁 base=version),冲突自动接管 + Toast(FR-5/FR-6)。
class ParamsPage extends StatefulWidget {
  final AdminState state;
  const ParamsPage({super.key, required this.state});

  @override
  State<ParamsPage> createState() => _ParamsPageState();
}

class _ParamsPageState extends State<ParamsPage> {
  final _editor = TextEditingController();

  ParamsStore get store => widget.state.params;

  @override
  void initState() {
    super.initState();
    store.addListener(_syncFromStore);
    _syncFromStore(); // 进页立即投影一次(已加载完成时 store 不再 notify,控制器会留空)
    // ignore: discarded_futures
    store.ensureLoaded();
  }

  @override
  void dispose() {
    store.removeListener(_syncFromStore);
    _editor.dispose();
    super.dispose();
  }

  /// JSON 编辑器文本重写规则(design §2 光标不变式):
  /// lastOrigin==json(用户正在打字)绝不动控制器;否则文本不一致才重写,光标置文末。
  void _syncFromStore() {
    if (store.lastOrigin == EditOrigin.json) return;
    final pretty = store.prettyJson;
    if (_editor.text == pretty) return;
    _editor.value = TextEditingValue(
        text: pretty,
        selection: TextSelection.collapsed(offset: pretty.length));
  }

  /// 拷贝最终 JSON(与 dev 端文本配置页同语义,供留档/比对)。
  Future<void> _copy() async {
    await Clipboard.setData(ClipboardData(text: store.prettyJson));
    if (mounted) TopToast.show(context, '已拷贝最终 JSON');
  }

  @override
  Widget build(BuildContext context) {
    final t = context.tokens;
    return ListenableBuilder(
      listenable: store,
      builder: (context, _) {
        final err = store.loadFailed
            ? '参数加载失败,禁止自动保存(防止覆盖线上版本):${store.saveError};切出本页再回来可重试'
            : store.jsonError.isNotEmpty
                ? store.jsonError
                : (store.savePhase == SavePhase.failed ? store.saveError : '');
        return ListView(
          padding: const EdgeInsets.fromLTRB(24, 20, 24, 24),
          children: [
            Row(children: [
              Text('文本配置',
                  style: TextStyle(
                      fontSize: 21, fontWeight: FontWeight.w700, color: t.ink)),
              const SizedBox(width: 12),
              if (store.version > 0)
                Container(
                  padding:
                      const EdgeInsets.symmetric(horizontal: 9, vertical: 3),
                  decoration: BoxDecoration(
                      color: t.primarySoft,
                      borderRadius: BorderRadius.circular(99)),
                  child: Text('版本 ${store.version}',
                      style: TextStyle(
                          fontSize: 11,
                          fontWeight: FontWeight.w700,
                          color: t.primaryInk)),
                ),
              const Spacer(),
              SaveStateText(store: store),
              const SizedBox(width: 12),
              OutlinedButton.icon(
                onPressed: store.loading ? null : _copy,
                icon: const Icon(Icons.copy_all, size: 15),
                label: const Text('拷贝'),
              ),
            ]),
            const SizedBox(height: 6),
            Text('任一改动防抖 1s 自动保存并写审计(params_update);更新立即生效于下一次 verify-task;历史版本与回滚见侧栏「版本管理」',
                style: TextStyle(fontSize: 12, color: t.dim)),
            const SizedBox(height: 14),
            if (err.isNotEmpty)
              Container(
                margin: const EdgeInsets.only(bottom: 12),
                padding:
                    const EdgeInsets.symmetric(horizontal: 12, vertical: 9),
                decoration: BoxDecoration(
                    color: t.dangerSoft,
                    borderRadius: BorderRadius.circular(8)),
                child:
                    Text(err, style: TextStyle(fontSize: 12.5, color: t.danger)),
              ),
            if (store.loading)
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
                        fontSize: 12.5,
                        fontFamily: AppConst.fontMono,
                        color: t.ink),
                    decoration: const InputDecoration(
                      border: InputBorder.none,
                      hintText: '全量配置 JSON;与左侧表单页同一份数据',
                    ),
                    onChanged: store.editFromJsonText,
                  ),
                ),
              ),
          ],
        );
      },
    );
  }
}

