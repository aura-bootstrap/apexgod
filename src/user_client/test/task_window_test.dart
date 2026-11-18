import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/traditional/app_state.dart';
import 'package:fengshen_user_client/modes/traditional/engine_client.dart';
import 'package:fengshen_user_client/modes/traditional/models.dart';

/// 假引擎客户端:内存里持 150 个任务,按分页参数出窗。
class FakeClient extends EngineClient {
  final List<TaskInfo> all = [
    for (var i = 150; i >= 1; i--)
      TaskInfo(i, 't$i', '', '', const [], '', '', 'created',
          30, 0, 0, 0, 0, 0, ''),
  ];

  @override
  Future<TaskWindow> tasks(
      {int beforeId = 0, int afterId = 0, int limit = 100}) async {
    Iterable<TaskInfo> page;
    if (afterId > 0) {
      // 与引擎 ListTasksAfter 同语义:id>afterId 里最小的 limit 条,返回倒序
      final asc =
          all.reversed.where((t) => t.id > afterId).take(limit).toList();
      page = asc.reversed;
    } else {
      page = all.where((t) => beforeId <= 0 || t.id < beforeId).take(limit);
    }
    final list = page.toList();
    return TaskWindow(
      list,
      all.length,
      list.isNotEmpty && list.first.id < all.first.id,
      list.isNotEmpty && list.last.id > all.last.id,
    );
  }
}

void main() {
  test('任务窗口:首窗最新 100 条,双向滚动滑动窗口,内存恒 ≤100', () async {
    final st = AppState(FakeClient());

    // 首窗:最新 100 条(150..51),下方还有
    await st.refreshTasks();
    expect(st.taskList.length, 100);
    expect(st.taskList.first.id, 150);
    expect(st.taskList.last.id, 51);
    expect(st.taskTotal, 150);
    expect(st.hasNewerTasks, isFalse);
    expect(st.hasOlderTasks, isTrue);

    // 往下滚:追加 50..1,窗口裁掉顶部(150..101),内容变为 100..1
    await st.loadOlderTasks();
    expect(st.taskList.length, 100);
    expect(st.taskList.first.id, 100);
    expect(st.taskList.last.id, 1);
    expect(st.hasNewerTasks, isTrue); // 顶端被裁 → 上方有更新任务
    expect(st.hasOlderTasks, isFalse); // 已到底

    // 继续往下:无更旧,不变
    await st.loadOlderTasks();
    expect(st.taskList.first.id, 100);

    // 往上滚:前插 150..101,窗口裁掉尾部(50..1),内容回到 150..51
    await st.loadNewerTasks();
    expect(st.taskList.length, 100);
    expect(st.taskList.first.id, 150);
    expect(st.taskList.last.id, 51);
    expect(st.hasNewerTasks, isFalse);
    expect(st.hasOlderTasks, isTrue);
  });

  test('任务窗口:原位刷新锚定窗口顶 id,选中任务被裁后快照仍可读', () async {
    final st = AppState(FakeClient());
    await st.refreshTasks();
    st.openTask(120); // 窗口内选中
    expect(st.selectedTask?.id, 120);

    // 往下滑两屏:120 被裁出窗口
    await st.loadOlderTasks();
    expect(st.taskList.any((t) => t.id == 120), isFalse);
    expect(st.selectedTaskId, 120);
    expect(st.selectedTask?.id, 120); // 快照兜底,运行页头部仍可显示

    // 原位刷新:窗口不跳回最新
    await st.refreshTasks();
    expect(st.taskList.first.id, 100);
  });

  test('任务窗口:小列表(3 条)无窗口外方向', () async {
    final c = FakeClient();
    c.all.removeRange(0, 147); // 剩 id 3..1
    final st = AppState(c);
    await st.refreshTasks();
    expect(st.taskList.length, 3);
    expect(st.hasNewerTasks, isFalse);
    expect(st.hasOlderTasks, isFalse);
  });
}
