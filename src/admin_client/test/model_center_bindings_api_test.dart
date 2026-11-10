import 'dart:convert';

import 'package:flutter_test/flutter_test.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';
import 'package:fengshen_admin_client/api.dart';
import 'package:fengshen_admin_client/model_center_bindings.dart';

Map<String, dynamic> bindingSnapshotJson([int revision = 0]) => {
  'schema_version': 1, 'revision': revision, 'bindings': <String, dynamic>{},
};

void main() {
  test('typed bindings use local raw routes, exact bodies and no credentials or replay', () async {
    final calls = <http.Request>[];
    final api = AdminApi('http://127.0.0.1:9999', 'server-secret', localToken: 'local',
      clientFactory: () => MockClient((request) async {
        calls.add(request);
        expect(request.followRedirects, isFalse);
        expect(request.headers['X-Fengshen-Token'], 'local');
        expect(request.headers.containsKey('Authorization'), isFalse);
        return http.Response(jsonEncode(bindingSnapshotJson(7)), 200);
      }));
    expect((await api.modelCenterBindings()).revision, BigInt.from(7));
    final selection = BindingSelection(inventoryId: 'inventory_1',
      files: const [BindingFileRef('whisper-asr', 'file_1')],
      component: BindingComponent('whisper-stream', 'v1', 'a' * 64, 'fengshen.whispercpp.stream/v1'), device: 'cpu');
    await api.putModelCenterBinding('highlight.transcribe', selection, expectedRevision: BigInt.from(7));
    await api.deleteModelCenterBinding('highlight.transcribe', expectedRevision: BigInt.from(8));
    expect(calls.map((r) => '${r.method} ${r.url.path}'), [
      'GET /api/model-center/bindings', 'PUT /api/model-center/bindings/highlight.transcribe',
      'DELETE /api/model-center/bindings/highlight.transcribe',
    ]);
    expect(calls.first.body, isEmpty);
    expect(jsonDecode(calls[1].body), {'expected_revision': 7, ...selection.toJson()});
    expect(jsonDecode(calls[2].body), {'expected_revision': 8});
  });

  test('uint64 revisions round trip without rounding or clamping', () async {
    final max = BigInt.parse('18446744073709551615');
    String? body;
    final api = AdminApi('http://127.0.0.1:9999', '', clientFactory: () => MockClient((request) async {
      body = request.body;
      return http.Response('{"schema_version":1,"revision":18446744073709551615,"bindings":{}}', 200);
    }));
    expect((await api.modelCenterBindings()).revision, max);
    await api.deleteModelCenterBinding('image.face', expectedRevision: max);
    expect(body, '{"expected_revision":18446744073709551615}');
  });

  test('409 is retained and never retried; invalid scene never sends', () async {
    var calls = 0;
    final api = AdminApi('http://127.0.0.1:9999', '', clientFactory: () => MockClient((_) async {
      calls++;
      return http.Response('{"error":{"code":"center_binding_stale","message":"refresh"}}', 409);
    }));
    await expectLater(api.deleteModelCenterBinding('image.face', expectedRevision: BigInt.zero),
      throwsA(isA<ApiException>().having((e) => e.conflict, 'conflict', true)));
    expect(calls, 1);
    await expectLater(api.deleteModelCenterBinding('../commands', expectedRevision: BigInt.zero), throwsArgumentError);
    expect(calls, 1);
  });

  test('full six-scene snapshot preserves binding refs and nested uint64', () async {
    final bindings = <String, dynamic>{};
    for (final scene in bindingScenes.keys) {
      final component = BindingComponent(bindingComponents[scene]!.first, 'actual-v3', 'b' * 64, 'runtime/v1');
      final models = scene == 'highlight.transcribe' ? ['whisper-asr']
          : scene == 'timbre.separate' ? ['demucs-ft'] : bindingModels[scene]!;
      bindings[scene] = {
        'ref': {'scene': scene, 'revision': 2, 'sha256': 'c' * 64},
        'inventory_id': 'current_inventory', 'device': 'cuda:255', 'component': component.toJson(),
        'files': models.map((id) => BindingFileRef(id, 'file_${id.replaceAll('-', '_')}').toJson()).toList(),
      };
    }
    final api = AdminApi('http://127.0.0.1:9999', '', clientFactory: () => MockClient((_) async =>
      http.Response(jsonEncode({'schema_version': 1, 'revision': 2, 'bindings': bindings}), 200)));
    final snapshot = await api.modelCenterBindings();
    expect(snapshot.bindings, hasLength(6));
    expect(snapshot.bindings['timbre.convert']!.selection.files, hasLength(4));
    expect(snapshot.bindings['highlight.vision']!.revision, BigInt.two);
  });

  test('invalid opaque input, arbitrary path and command URL never send', () async {
    var calls = 0;
    final api = AdminApi('http://127.0.0.1:9999', '', clientFactory: () => MockClient((_) async {
      calls++;
      return http.Response('{}', 200);
    }));
    for (final inventory in ['W:/weights', 'https://command', 'token=value']) {
      await expectLater(api.putModelCenterBinding('highlight.score', BindingSelection(
        inventoryId: inventory, files: const [BindingFileRef('local-text', 'file')],
        component: BindingComponent('llama-runtime', 'actual', 'a' * 64, 'runtime/v1'), device: 'cpu'),
        expectedRevision: BigInt.zero), throwsArgumentError);
    }
    expect(calls, 0);
  });

  for (final raw in [
    '{"schema_version":1,"revision":-1,"bindings":{}}',
    '{"schema_version":1,"revision":1.5,"bindings":{}}',
    '{"schema_version":1,"revision":"1","bindings":{}}',
    '{"schema_version":1,"revision":18446744073709551616,"bindings":{}}',
    '{"schema_version":1,"revision":0,"bindings":[]}',
    '{"schema_version":1,"revision":0,"bindings":{},"error":"arbitrary path"}',
  ]) {
    test('reject malformed snapshot $raw', () async {
      final api = AdminApi('http://127.0.0.1:9999', '', clientFactory: () => MockClient((_) async => http.Response(raw, 200)));
      await expectLater(api.modelCenterBindings(), throwsFormatException);
    });
  }
}
