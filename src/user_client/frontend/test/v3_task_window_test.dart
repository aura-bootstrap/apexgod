import 'package:flutter_test/flutter_test.dart';

import 'package:fengshen_user_client/modes/ai/app_state.dart';
import 'package:fengshen_user_client/modes/ai/engine_client.dart';
import 'package:fengshen_user_client/modes/ai/models.dart';

/// 假引擎：150 个字符串 ID 任务，严格按 sequence 游标分页。
class FakeClient extends EngineClient {
  final List<TaskInfo> all = [
    for (var i = 150; i >= 1; i--)
      TaskInfo(
        sequence: i,
        id: 'job-$i',
        name: 't$i',
        status: 'queued',
        createdAt: DateTime.utc(2026, 1, 1),
        updatedAt: DateTime.utc(2026, 1, 1),
      ),
  ];
  final beforeCalls = <int>[];
  final afterCalls = <int>[];

  @override
  Future<TaskWindow> tasks(
      {int beforeSequence = 0,
      int afterSequence = 0,
      int limit = 100}) async {
    beforeCalls.add(beforeSequence);
    afterCalls.add(afterSequence);
    Iterable<TaskInfo> page;
    if (afterSequence > 0) {
      final asc = all.reversed
          .where((t) => t.sequence > afterSequence)
          .take(limit)
          .toList();
      page = asc.reversed;
    } else {
      page = all
          .where((t) => beforeSequence <= 0 || t.sequence < beforeSequence)
          .take(limit);
    }
    final list = page.toList();
    return TaskWindow(
      list,
      all.length,
      list.isNotEmpty && list.first.sequence < all.first.sequence,
      list.isNotEmpty && list.last.sequence > all.last.sequence,
    );
  }
}

void main() {
  test('任务窗口:string ID 不参与分页，双向滚动只用 sequence', () async {
    final client = FakeClient();
    final st = AppState(client);

    await st.refreshTasks();
    expect(st.taskList.length, 100);
    expect(st.taskList.first.id, 'job-150');
    expect(st.taskList.last.id, 'job-51');
    expect(st.taskTotal, 150);
    expect(st.hasNewerTasks, isFalse);
    expect(st.hasOlderTasks, isTrue);

    await st.loadOlderTasks();
    expect(client.beforeCalls.last, 51);
    expect(st.taskList.length, 100);
    expect(st.taskList.first.id, 'job-100');
    expect(st.taskList.last.id, 'job-1');
    expect(st.hasNewerTasks, isTrue);
    expect(st.hasOlderTasks, isFalse);

    await st.loadOlderTasks();
    expect(st.taskList.first.id, 'job-100');

    await st.loadNewerTasks();
    expect(client.afterCalls.last, 100);
    expect(st.taskList.length, 100);
    expect(st.taskList.first.id, 'job-150');
    expect(st.taskList.last.id, 'job-51');
    expect(st.hasNewerTasks, isFalse);
    expect(st.hasOlderTasks, isTrue);
  });

  test('任务窗口:原位刷新锚定窗口顶 sequence，裁出后保留选中快照', () async {
    final client = FakeClient();
    final st = AppState(client);
    await st.refreshTasks();
    st.openTask('job-120');
    expect(st.selectedTask?.id, 'job-120');

    await st.loadOlderTasks();
    expect(st.taskList.any((t) => t.id == 'job-120'), isFalse);
    expect(st.selectedTaskId, 'job-120');
    expect(st.selectedTask?.id, 'job-120');

    await st.refreshTasks();
    expect(client.beforeCalls.last, 101);
    expect(st.taskList.first.id, 'job-100');
  });

  test('任务窗口:小列表无窗口外方向', () async {
    final c = FakeClient();
    c.all.removeRange(0, 147);
    final st = AppState(c);
    await st.refreshTasks();
    expect(st.taskList.length, 3);
    expect(st.taskList.map((t) => t.id), ['job-3', 'job-2', 'job-1']);
    expect(st.hasNewerTasks, isFalse);
    expect(st.hasOlderTasks, isFalse);
  });
}
