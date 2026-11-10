import 'dart:convert';

const bindingScenes = <String, String>{
  'highlight.transcribe': '高光转写（可选 VAD）',
  'highlight.score': '本地文本评分',
  'highlight.vision': '本地视觉（含 projector）',
  'timbre.separate': '音源分离（Demucs / FT）',
  'timbre.convert': '音色转换（Seed-VC 套件）',
  'image.face': '本机人脸预检（正脸 / 侧脸）',
};
const bindingModels = <String, List<String>>{
  'highlight.transcribe': ['whisper-asr', 'whisper-vad'],
  'highlight.score': ['local-text'],
  'highlight.vision': ['local-vision'],
  'timbre.separate': ['demucs', 'demucs-ft'],
  'timbre.convert': ['seed-vc', 'seed-whisper', 'campplus', 'bigvgan'],
  'image.face': ['haar-frontal', 'haar-profile'],
};
const bindingComponents = <String, List<String>>{
  'highlight.transcribe': ['whisper-batch', 'whisper-stream'],
  'highlight.score': ['llama-runtime'],
  'highlight.vision': ['llama-runtime'],
  'timbre.separate': ['demucs-runner'],
  'timbre.convert': ['seedvc-runner'],
  'image.face': ['haar-consumer'],
};
final _maxRevision = BigInt.parse('18446744073709551615');
bool bindingOpaque(Object? value) => value is String && RegExp(r'^[A-Za-z0-9_-]{1,128}$').hasMatch(value);
bool _digest(Object? value) => value is String && RegExp(r'^[a-f0-9]{64}$').hasMatch(value);
void validateBindingRevision(BigInt revision) {
  if (revision.isNegative || revision > _maxRevision) throw ArgumentError('绑定版本超出 uint64');
}
void validateBindingScene(String scene) {
  if (!bindingScenes.containsKey(scene)) throw ArgumentError.value(scene, 'scene');
}

// Tokenize before JSON decoding so uint64 never passes through double or signed int.
Map<String, dynamic> decodeBindingSnapshot(String raw) {
  final tokens = RegExp(r'"(?:\\.|[^"\\])*"|-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?|[^\s]');
  final out = StringBuffer();
  var offset = 0;
  String previous = '', beforePrevious = '';
  for (final match in tokens.allMatches(raw)) {
    final token = match.group(0)!;
    out.write(raw.substring(offset, match.start));
    if (previous == ':' && beforePrevious == 'revision') {
      if (!RegExp(r'^(0|[1-9][0-9]*)$').hasMatch(token)) throw const FormatException('绑定版本必须为 uint64 整数');
      final revision = BigInt.parse(token);
      if (revision > _maxRevision) throw const FormatException('绑定版本超出 uint64');
      out.write(jsonEncode(token));
    } else {
      out.write(token);
    }
    beforePrevious = previous;
    previous = token.startsWith('"') ? '${jsonDecode(token)}' : token;
    offset = match.end;
  }
  out.write(raw.substring(offset));
  final decoded = jsonDecode(out.toString(), reviver: (key, value) =>
    key == 'revision' && value is String ? BigInt.parse(value) : value);
  if (decoded is! Map<String, dynamic>) throw const FormatException('绑定响应必须为对象');
  return decoded;
}

class BindingFileRef {
  final String modelId, fileId;
  const BindingFileRef(this.modelId, this.fileId);
  Map<String, dynamic> toJson() => {'model_id': modelId, 'file_id': fileId};
  factory BindingFileRef.fromJson(Map<String, dynamic> json) {
    if (json['model_id'] is! String || !bindingOpaque(json['file_id'])) throw const FormatException('绑定文件引用无效');
    return BindingFileRef(json['model_id'] as String, json['file_id'] as String);
  }
}

class BindingComponent {
  final String id, version, manifestSha256, protocol;
  const BindingComponent(this.id, this.version, this.manifestSha256, this.protocol);
  String get key => '$id|$version|$manifestSha256|$protocol';
  Map<String, dynamic> toJson() => {'id': id, 'version': version, 'manifest_sha256': manifestSha256, 'protocol': protocol};
  bool validFor(String scene) => (bindingComponents[scene]?.contains(id) ?? false) &&
    RegExp(r'^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$').hasMatch(version) &&
    !version.contains('..') && !version.endsWith('.') && _digest(manifestSha256) &&
    RegExp(r'^[A-Za-z0-9._:/-]{1,256}$').hasMatch(protocol);
  factory BindingComponent.fromJson(Map<String, dynamic> json) {
    if (['id', 'version', 'manifest_sha256', 'protocol'].any((key) => json[key] is! String)) {
      throw const FormatException('绑定组件引用无效');
    }
    return BindingComponent(json['id'] as String, json['version'] as String,
      json['manifest_sha256'] as String, json['protocol'] as String);
  }
}

class BindingSelection {
  final String inventoryId, device;
  final List<BindingFileRef> files;
  final BindingComponent? component;
  const BindingSelection({this.inventoryId = '', this.files = const [], this.component, this.device = ''});
  Map<String, dynamic> toJson() => {'inventory_id': inventoryId,
    'files': files.map((file) => file.toJson()).toList(), 'component': component?.toJson(), 'device': device};
  bool validFor(String scene) {
    final allowed = bindingModels[scene];
    final ids = files.map((f) => f.modelId).toSet();
    final required = scene == 'highlight.transcribe' ? ['whisper-asr'] : allowed;
    return bindingOpaque(inventoryId) && component != null && component!.validFor(scene) &&
      RegExp(r'^(cpu|auto|cuda|metal|vulkan|(?:cuda|vulkan):(?:0|[1-9][0-9]{0,2}))$').hasMatch(device) &&
      (!device.contains(':') || int.parse(device.split(':').last) <= 255) &&
      files.isNotEmpty && files.length <= 256 && files.map((f) => f.fileId).toSet().length == files.length &&
      files.every((file) => bindingOpaque(file.fileId) && (allowed?.contains(file.modelId) ?? false)) &&
      (scene == 'timbre.separate' ? ids.length == 1 : required != null && required.every(ids.contains));
  }
}

class BindingView {
  final BindingSelection selection;
  final String scene, sha256;
  final BigInt revision;
  const BindingView({required this.selection, required this.scene, required this.sha256, required this.revision});
  factory BindingView.fromJson(String scene, Map<String, dynamic> json) {
    final ref = json['ref'];
    final files = json['files'];
    if (ref is! Map || ref['scene'] != scene || ref['revision'] is! BigInt ||
        (ref['revision'] as BigInt) <= BigInt.zero || !_digest(ref['sha256']) ||
        files is! List || json['component'] is! Map<String, dynamic> ||
        json['inventory_id'] is! String || json['device'] is! String) {
      throw const FormatException('场景绑定响应无效');
    }
    final selection = BindingSelection(inventoryId: json['inventory_id'] as String,
      device: json['device'] as String,
      files: List.unmodifiable(files.map((file) => BindingFileRef.fromJson(Map<String, dynamic>.from(file as Map)))),
      component: BindingComponent.fromJson(json['component'] as Map<String, dynamic>));
    if (!selection.validFor(scene)) throw const FormatException('场景绑定组成无效');
    return BindingView(selection: selection, scene: scene, sha256: ref['sha256'] as String, revision: ref['revision'] as BigInt);
  }
}

class BindingSnapshot {
  final BigInt revision;
  final Map<String, BindingView> bindings;
  final String error;
  const BindingSnapshot({required this.revision, required this.bindings, this.error = ''});
  factory BindingSnapshot.fromJson(Map<String, dynamic> json) {
    if (json['schema_version'] != 1 || json['schema_version'] is! int || json['revision'] is! BigInt ||
        json['bindings'] is! Map<String, dynamic> || (json.containsKey('error') && json['error'] is! String)) {
      throw const FormatException('绑定快照格式无效');
    }
    final revision = json['revision'] as BigInt;
    if (revision.isNegative || revision > _maxRevision) throw const FormatException('绑定版本无效');
    final error = json['error'] as String? ?? '';
    if (!['', 'bindings_corrupt', 'bindings_read_only', 'bindings_external_change', 'bindings_commit_uncertain', 'bindings_write_failed'].contains(error)) {
      throw const FormatException('绑定存储诊断无效');
    }
    final bindings = <String, BindingView>{};
    for (final entry in (json['bindings'] as Map<String, dynamic>).entries) {
      if (!bindingScenes.containsKey(entry.key) || entry.value is! Map<String, dynamic>) throw const FormatException('绑定场景无效');
      final view = BindingView.fromJson(entry.key, entry.value as Map<String, dynamic>);
      if (view.revision > revision) throw const FormatException('绑定版本不一致');
      bindings[entry.key] = view;
    }
    return BindingSnapshot(revision: revision, bindings: Map.unmodifiable(bindings), error: error);
  }
}
