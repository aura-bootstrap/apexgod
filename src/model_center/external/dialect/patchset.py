#!/usr/bin/env python3
"""Dialect experiment patchset + ledger manager (static anchors, byte-reversible).

Commands:
  python patchset.py apply
  python patchset.py remove --routes s2s,cosy3 --reason "实验淘汰"
  python patchset.py remove --routes qwen3tts --cascade-dependents --reason "连带移除依赖路线"
  python patchset.py remove --routes all
  python patchset.py status
"""
from __future__ import annotations

import argparse
import datetime as dt
import json
from pathlib import Path
import shutil
import subprocess

SCRIPT_DIR = Path(__file__).resolve().parent
REPO = SCRIPT_DIR.parents[3]
LEDGER_PATH = SCRIPT_DIR / "dialect_experiment_ledger.json"
GOFMT = r"C:\Program Files\Go\bin\gofmt.exe" if Path(r"C:\Program Files\Go\bin\gofmt.exe").is_file() else "gofmt"

MC = "src/model_center"
ENG_MC = "src/engine/modelclient"


def ib(route, file, hid, anchor, insert):
    return {"kind": "insert_before", "route": route, "file": file, "id": hid, "anchor": anchor, "insert": insert}


def ia(route, file, hid, anchor, insert):
    return {"kind": "insert_after", "route": route, "file": file, "id": hid, "anchor": anchor, "insert": insert}


def rep(route, file, hid, old, new):
    return {"kind": "replace", "route": route, "file": file, "id": hid, "old": old, "new": new}


SCENES_HEAD_OLD = "\treturn []SceneDefinition{"
SCENES_HEAD_NEW = "\tscenes := []SceneDefinition{"
SCENES_TAIL_OLD = "\t}\n}\n\nfunc RuntimeScene("
SCENES_TAIL_NEW = "\t}\n\treturn append(scenes, extraDialectScenes()...)\n}\n\nfunc RuntimeScene("

HOOKS = [
    # core catalog/scene/model id hooks
    ib("core", f"{MC}/cmd/apexgod-model-center/catalog.go", "core-catalog-append",
       "\treturn models\n}",
       "\tfor _, fn := range dialectCatalogAppenders {\n\t\tmodels = fn(models)\n\t}"),
    rep("core", f"{MC}/internal/integration/runtime.go", "core-int-scenes-head",
        SCENES_HEAD_OLD, SCENES_HEAD_NEW),
    rep("core", f"{MC}/internal/integration/runtime.go", "core-int-scenes-tail",
        SCENES_TAIL_OLD, SCENES_TAIL_NEW),
    rep("core", f"{ENG_MC}/runtime.go", "core-mc-scenes-head",
        SCENES_HEAD_OLD, SCENES_HEAD_NEW),
    rep("core", f"{ENG_MC}/runtime.go", "core-mc-scenes-tail",
        SCENES_TAIL_OLD, SCENES_TAIL_NEW),

    rep("core", f"{MC}/internal/registry/store.go", "core-known-model-id",
        "\treturn false\n}\n\nfunc decodeLegacy",
        "\treturn dialectModelIDs[id]\n}\n\nfunc decodeLegacy"),

    ib("core", f"{MC}/cmd/apexgod-model-center/autobind.go", "core-autobind-protocol",
       "\tswitch id {\n\tcase \"whisper-batch\":",
       "\tif p, ok := dialectSceneProtocols[scene]; ok {\n\t\treturn p\n\t}"),
    ia("core", f"{MC}/cmd/apexgod-model-center/autobind.go", "core-autobind-gpu-device",
       '\t} else if strings.Contains(component.Version, "vulkan") {\n\t\trequest.Device = "vulkan"\n\t}',
       "\tif dialectGPUScenes[scene] {\n\t\trequest.Device = \"cuda\"\n\t}"),

    ib("core", f"{MC}/cmd/apexgod-model-center/binding_manager.go", "core-adapter-supported",
       "\tswitch binding.Scene {\n\tcase \"highlight.transcribe\":",
       "\tif fn, ok := dialectComponentAdapters[binding.Scene]; ok {\n\t\treturn fn(c)\n\t}"),

    # runtimejobs Body / Result
    ia("core", f"{MC}/internal/runtimejobs/types.go", "core-body-dialect-field",
       "\tSeparate   *SeparateInput                    `json:\"separate,omitempty\"`",
       "\tDialect    *DialectInput                     `json:\"dialect,omitempty\"`"),
    ia("core", f"{MC}/internal/runtimejobs/types.go", "core-body-dialect-count",
       "\tfor _, ok := range []bool{b.Transcribe != nil, b.Score != nil, b.Vision != nil, b.Separate != nil, b.Convert != nil, b.Face != nil, b.Rewrite != nil, b.Remove != nil} {\n\t\tif ok {\n\t\t\tn++\n\t\t}\n\t}",
       "\tif b.Dialect != nil {\n\t\tn++\n\t}"),
    ib("core", f"{MC}/internal/runtimejobs/types.go", "core-body-contract-dispatch",
       "\tswitch scene {",
       "\tif c, ok := dialectSceneContracts[scene]; ok {\n\t\treturn c.body(&b)\n\t}"),
    ib("core", f"{MC}/internal/runtimejobs/types.go", "core-result-contract-dispatch",
       "\tswitch req.Binding.Scene {",
       "\tif c, ok := dialectSceneContracts[req.Binding.Scene]; ok {\n\t\treturn c.result(&r, &req.Body)\n\t}"),

    # integration runtime_client.go
    ia("core", f"{MC}/internal/integration/runtime_client.go", "core-int-body-dialect-field",
       "\tSeparate   *RuntimeAssetInput          `json:\"separate,omitempty\"`",
       "\tDialect    *RuntimeDialectInput        `json:\"dialect,omitempty\"`"),
    ia("core", f"{MC}/internal/integration/runtime_client.go", "core-int-body-dialect-count",
       "\tfor _, v := range []bool{b.Transcribe != nil, b.Score != nil, b.Vision != nil, b.Separate != nil, b.Convert != nil, b.Face != nil, b.Remove != nil} {\n\t\tif v {\n\t\t\tn++\n\t\t}\n\t}",
       "\tif b.Dialect != nil {\n\t\tn++\n\t}"),
    ib("core", f"{MC}/internal/integration/runtime_client.go", "core-int-body-dispatch",
       "\tswitch scene {",
       "\tif c, ok := dialectRuntimeSceneContracts[scene]; ok {\n\t\treturn c.body(&b)\n\t}"),
    ib("core", f"{MC}/internal/integration/runtime_client.go", "core-int-result-dispatch",
       "\tswitch req.Binding.Scene {",
       "\tif c, ok := dialectRuntimeSceneContracts[req.Binding.Scene]; ok {\n\t\treturn c.result(&r, &req.Body)\n\t}"),

    # engine modelclient runtime_client.go
    ia("core", f"{ENG_MC}/runtime_client.go", "core-mc-body-dialect-field",
       "\tSeparate   *RuntimeAssetInput      `json:\"separate,omitempty\"`",
       "\tDialect    *RuntimeDialectInput    `json:\"dialect,omitempty\"`"),
    ia("core", f"{ENG_MC}/runtime_client.go", "core-mc-body-dialect-count",
       "\tfor _, v := range []bool{b.Transcribe != nil, b.Score != nil, b.Vision != nil, b.Separate != nil, b.Convert != nil, b.Face != nil, b.Rewrite != nil, b.Remove != nil} {\n\t\tif v {\n\t\t\tn++\n\t\t}\n\t}",
       "\tif b.Dialect != nil {\n\t\tn++\n\t}"),
    ib("core", f"{ENG_MC}/runtime_client.go", "core-mc-body-dispatch",
       "\tswitch scene {",
       "\tif c, ok := dialectRuntimeSceneContracts[scene]; ok {\n\t\treturn c.body(&b)\n\t}"),
    ib("core", f"{ENG_MC}/runtime_client.go", "core-mc-result-dispatch",
       "\tswitch req.Binding.Scene {",
       "\tif c, ok := dialectRuntimeSceneContracts[req.Binding.Scene]; ok {\n\t\treturn c.result(&r, &req.Body)\n\t}"),

    # shim hooks
    ia("core", f"{MC}/internal/shim/shim.go", "core-shim-mode-const",
       '\tModeLlama         = "llama"',
       '\tModeDialect       = "dialect"'),
    rep("core", f"{MC}/internal/shim/shim.go", "core-shim-mode-switch",
        "\tcase ModeWhisperStream, ModeWhisperBatch, ModeTimbre, ModeHaar, ModeLlama:",
        "\tcase ModeWhisperStream, ModeWhisperBatch, ModeTimbre, ModeHaar, ModeLlama, ModeDialect:"),
    ia("core", f"{MC}/internal/shim/shim.go", "core-shim-struct-fields",
       "\tllamaLogDone chan struct{}",
       "dialectMu      sync.Mutex\ndialectChild   Child\ndialectCancel  context.CancelFunc\ndialectBase    string\ndialectStarted bool\ndialectLogDone chan struct{}"),
    ia("core", f"{MC}/internal/shim/shim.go", "core-shim-routes",
       '\tmux.HandleFunc("POST /v1/chat/completions", s.llamaProxyChat)',
       '\tmux.HandleFunc("POST /v1/dialect/start", s.startDialect)\n\tmux.HandleFunc("POST /v1/dialect/stop", s.stopDialect)\n\tmux.HandleFunc("GET /v1/dialect/health", s.dialectProxyHealth)\n\tmux.HandleFunc("POST /v1/dialect/convert", s.dialectProxyConvert)'),
    ia("core", f"{MC}/internal/shim/shim.go", "core-shim-close",
       "\ts.closeLlama()",
       "\ts.closeDialect()"),

    # runtimeadapter Executor hooks
    ia("core", f"{MC}/internal/runtimeadapter/executor.go", "core-exec-field",
       "\twhisper       *whisperWorkerPool",
       "\tdialect       *dialectRuntime"),
    ia("core", f"{MC}/internal/runtimeadapter/executor.go", "core-exec-init",
       "\t\te.whisper = newWhisperWorkerPool()",
       "\t\te.dialect = &dialectRuntime{}"),
    ib("core", f"{MC}/internal/runtimeadapter/executor.go", "core-exec-audio-dispatch",
       '\tswitch req.Binding.Scene {\n\tcase "highlight.transcribe":',
       "\tif _, ok := dialectAudioRoutes[req.Binding.Scene]; ok {\n\t\treturn e.dialectAudio(ctx, req, resolved, emit)\n\t}"),
    ia("core", f"{MC}/internal/runtimeadapter/executor.go", "core-exec-close",
       "\twhisperErr := e.whisper.close()\n\te.llama.unload()",
       "\tif e.dialect != nil {\n\t\te.dialect.unload()\n\t}"),

    # ---------------- qwen3tts route hooks ----------------
    ia("qwen3tts", f"{MC}/internal/runtimejobs/types.go", "qw-body-field",
       "\tRemove     *SubtitleRemoveInput              `json:\"remove,omitempty\"`",
       "\tDialectRewrite *DialectRewriteInput          `json:\"dialect_rewrite,omitempty\"`"),
    ia("qwen3tts", f"{MC}/internal/runtimejobs/types.go", "qw-body-count",
       "\tfor _, ok := range []bool{b.Transcribe != nil, b.Score != nil, b.Vision != nil, b.Separate != nil, b.Convert != nil, b.Face != nil, b.Rewrite != nil, b.Remove != nil} {\n\t\tif ok {\n\t\t\tn++\n\t\t}\n\t}",
       "\tif b.DialectRewrite != nil {\n\t\tn++\n\t}"),
    ia("qwen3tts", f"{MC}/internal/runtimejobs/types.go", "qw-result-field",
       "\tVideo     *VideoResult                      `json:\"video,omitempty\"`",
       "\tDialectRewrite *DialectRewriteResult         `json:\"dialect_rewrite,omitempty\"`"),
    ia("qwen3tts", f"{MC}/internal/runtimejobs/types.go", "qw-result-count",
       "\tfor _, ok := range []bool{r.Items != nil, r.Stream != nil, r.Events != nil, r.Media != nil, r.Face != \"\", r.Rewrite != nil, r.Video != nil} {\n\t\tif ok {\n\t\t\tn++\n\t\t}\n\t}",
       "\tif r.DialectRewrite != nil {\n\t\tn++\n\t}"),

    ia("qwen3tts", f"{MC}/internal/integration/runtime_client.go", "qw-int-body-field",
       "\tRemove     *RuntimeSubtitleRemoveInput `json:\"remove,omitempty\"`",
       "\tDialectRewrite *RuntimeDialectRewriteInput `json:\"dialect_rewrite,omitempty\"`"),
    ia("qwen3tts", f"{MC}/internal/integration/runtime_client.go", "qw-int-body-count",
       "\tfor _, v := range []bool{b.Transcribe != nil, b.Score != nil, b.Vision != nil, b.Separate != nil, b.Convert != nil, b.Face != nil, b.Remove != nil} {\n\t\tif v {\n\t\t\tn++\n\t\t}\n\t}",
       "\tif b.DialectRewrite != nil {\n\t\tn++\n\t}"),
    ia("qwen3tts", f"{MC}/internal/integration/runtime_client.go", "qw-int-result-field",
       "\tVideo     *RuntimeVideoResult     `json:\"video,omitempty\"`",
       "\tDialectRewrite *RuntimeDialectRewriteResult `json:\"dialect_rewrite,omitempty\"`"),
    ia("qwen3tts", f"{MC}/internal/integration/runtime_client.go", "qw-int-result-count",
       "\tfor _, v := range []bool{r.Items != nil, r.Stream != nil, r.Events != nil, r.Media != nil, r.Face != \"\", r.Video != nil} {\n\t\tif v {\n\t\t\tn++\n\t\t}\n\t}",
       "\tif r.DialectRewrite != nil {\n\t\tn++\n\t}"),

    ia("qwen3tts", f"{ENG_MC}/runtime_client.go", "qw-mc-body-field",
       "\tRemove     *RuntimeRemoveInput     `json:\"remove,omitempty\"`",
       "\tDialectRewrite *RuntimeDialectRewriteInput `json:\"dialect_rewrite,omitempty\"`"),
    ia("qwen3tts", f"{ENG_MC}/runtime_client.go", "qw-mc-body-count",
       "\tfor _, v := range []bool{b.Transcribe != nil, b.Score != nil, b.Vision != nil, b.Separate != nil, b.Convert != nil, b.Face != nil, b.Rewrite != nil, b.Remove != nil} {\n\t\tif v {\n\t\t\tn++\n\t\t}\n\t}",
       "\tif b.DialectRewrite != nil {\n\t\tn++\n\t}"),
    ia("qwen3tts", f"{ENG_MC}/runtime_client.go", "qw-mc-result-field",
       "\tVideo     *RuntimeVideoResult     `json:\"video,omitempty\"`",
       "\tDialectRewrite *RuntimeDialectRewriteResult `json:\"dialect_rewrite,omitempty\"`"),
    ia("qwen3tts", f"{ENG_MC}/runtime_client.go", "qw-mc-result-count",
       "\tfor _, v := range []bool{r.Items != nil, r.Stream != nil, r.Events != nil, r.Media != nil, r.Face != \"\", r.Rewrite != nil, r.Video != nil} {\n\t\tif v {\n\t\t\tn++\n\t\t}\n\t}",
       "\tif r.DialectRewrite != nil {\n\t\tn++\n\t}"),

    rep("qwen3tts", f"{MC}/internal/runtimeadapter/executor.go", "qw-exec-score-bool",
        '\tscore := req.Binding.Scene == "highlight.score" || req.Binding.Scene == "highlight.vision" || req.Binding.Scene == "subtitle.rewrite"',
        '\tscore := req.Binding.Scene == "highlight.score" || req.Binding.Scene == "highlight.vision" || req.Binding.Scene == "subtitle.rewrite" || req.Binding.Scene == "dialect.rewrite"'),
    ib("qwen3tts", f"{MC}/internal/runtimeadapter/executor.go", "qw-exec-rewrite-case",
       '\tcase "timbre.separate", "timbre.convert":\n\t\treturn e.timbre(ctx, req, resolved, emit)',
       '\tcase "dialect.rewrite":\n\t\trelease = nil\n\t\treturn e.dialectRewrite(ctx, req, resolved, emit)'),
    ia("ming3", f"{MC}/cmd/dialect-runtime/main.go", "ming3-supervisor-profile",
       'version: "1.0.0-sccosy-vc-cuda", protocol: "dialect_sccosy_vc/v1", engine: "cosyvoice3"},',
       '\t"dialect-ming3-runner": {id: "dialect-ming3-runner", version: "1.0.0-dialect-ming3-cuda", protocol: "dialect_tts_ming3/v1", engine: "ming3-tts"},'),
]

# Test contract updates tracked reversibly in patchset
TEST_HOOKS = [
    rep('core', 'src/model_center/cmd/apexgod-model-center/catalog_test.go', 'test-catalog-count',
        '\tif len(models) != len(tests) {',
        '\tif len(models) != len(tests)+dialectExtraModelCount() {'),
    rep('core', 'src/model_center/internal/components/components_test.go', 'test-components-count',
        '\tif len(list) != 8 {',
        '\tif len(list) != len(IDs) {'),
    rep('core', 'src/model_center/internal/integration/runtime_test.go', 'test-scenes-count',
        '\tif len(scenes) != 8 {',
        '\twantScenes, wantAssets := dialectExpectedSceneAssetCounts()\n\tif len(scenes) != wantScenes {'),
    rep('core', 'src/model_center/internal/integration/runtime_test.go', 'test-assets-count',
        '\tif len(assets) != 18 {',
        '\tif len(assets) != wantAssets {'),
    rep('core', 'src/model_center/cmd/apexgod-model-center/integration_snapshot_test.go', 'test-deps-snapshot-counts',
        'if len(s.Components) != 8 || len(s.Models) != 18 || !s.Stale || s.Complete || s.InventoryID != "" {',
        'if len(s.Components) != len(components.IDs) || len(s.Models) != len(catalog()) || !s.Stale || s.Complete || s.InventoryID != "" {'),
    rep('core', 'src/model_center/cmd/apexgod-model-center/binding_manager_test.go', 'test-capabilities-count',
        'if err != nil || len(value.Capabilities) != 8 {',
        'if err != nil || len(value.Capabilities) != len(integration.RuntimeScenes()) {'),
    rep('core', 'src/model_center/cmd/apexgod-model-center/dashboard_snapshot_test.go', 'test-report-rows-count',
        'if err != nil || json.Unmarshal(r.Models, &rows) != nil || len(rows) != 18 || r.Summary.Total != 18 || r.Summary.Present != present || r.Summary.Missing != missing || r.Summary.Unknown != unknown {',
        'if err != nil || json.Unmarshal(r.Models, &rows) != nil || len(rows) != len(catalog()) || r.Summary.Total != len(catalog()) || r.Summary.Present != present || r.Summary.Missing != missing || r.Summary.Unknown != unknown {'),
    rep('core', 'src/model_center/cmd/apexgod-model-center/dashboard_snapshot_test.go', 'test-report-cases-a',
        '\tcheck(0, 0, 18)\n\tid := opaqueID()',
        '\tn := len(catalog())\n\tcheck(0, 0, n)\n\tid := opaqueID()'),
    rep('core', 'src/model_center/cmd/apexgod-model-center/dashboard_snapshot_test.go', 'test-report-cases-b',
        '\trows := check(1, 16, 1)',
        '\trows := check(1, n-2, 1)'),
    rep('core', 'src/model_center/cmd/apexgod-model-center/dashboard_snapshot_test.go', 'test-report-cases-c',
        '\tinv.Complete = false\n\tcheck(1, 0, 17)',
        '\tinv.Complete = false\n\tcheck(1, 0, n-1)'),
    rep('core', 'src/model_center/cmd/apexgod-model-center/dashboard_snapshot_test.go', 'test-report-http-count',
        'if json.Unmarshal(w.Body.Bytes(), &report) != nil || report.Summary.Total != 18 || report.Summary.Unknown != 18 || len(report.Models) != 18 {',
        'if json.Unmarshal(w.Body.Bytes(), &report) != nil || report.Summary.Total != len(catalog()) || report.Summary.Unknown != len(catalog()) || len(report.Models) != len(catalog()) {'),
    rep('qwen3tts', 'src/model_center/cmd/apexgod-model-center/autobind_test.go', 'qw-test-autobind-fresh-count',
        '\tif view.Error != "" || view.Revision != 5 || len(view.Bindings) != 5 {',
        '\tif view.Error != "" || view.Revision != 6 || len(view.Bindings) != 6 {'),
    rep('qwen3tts', 'src/model_center/cmd/apexgod-model-center/autobind_test.go', 'qw-test-autobind-rev',
        '\tif after.Error != "" || after.Revision != before.Revision+2 {',
        '\tif after.Error != "" || after.Revision != before.Revision+3 {'),
    rep('qwen3tts', 'src/model_center/cmd/apexgod-model-center/autobind_test.go', 'qw-test-autobind-scenes',
        '\tfor _, scene := range []string{"highlight.score", "subtitle.rewrite"} {',
        '\tfor _, scene := range []string{"highlight.score", "subtitle.rewrite", "dialect.rewrite"} {'),
    rep('core', 'src/model_center/cmd/apexgod-model-center/dashboard_snapshot_test.go', 'test-report-cases-d',
        '\tinv.Stale = true\n\tcheck(0, 0, 18)\n\tinv.Stale = false\n\tinv.RegistryRevision++\n\tcheck(0, 0, 18)\n\tinv.RegistryRevision--\n\tinv.FinishedAt = time.Now().Add(-6 * time.Minute)\n\tcheck(0, 0, 18)\n\tinv.FinishedAt = time.Now()\n\tinv.RulesVersion = "old"\n\tcheck(0, 0, 18)',
        '\tinv.Stale = true\n\tcheck(0, 0, n)\n\tinv.Stale = false\n\tinv.RegistryRevision++\n\tcheck(0, 0, n)\n\tinv.RegistryRevision--\n\tinv.FinishedAt = time.Now().Add(-6 * time.Minute)\n\tcheck(0, 0, n)\n\tinv.FinishedAt = time.Now()\n\tinv.RulesVersion = "old"\n\tcheck(0, 0, n)'),
]
HOOKS.extend(TEST_HOOKS)


# Cue-mode ASR support (core dialect enhancement, reversible)
HOOKS.extend([{'anchor': '\tStream        bool                              `json:"stream"`',
  'file': 'src/model_center/internal/runtimejobs/types.go',
  'id': 'core-transcribe-cuemode-field',
  'insert': '\tCueMode       bool                              `json:"cue_mode,omitempty"`',
  'kind': 'insert_after',
  'route': 'core'},
 {'file': 'src/model_center/internal/runtimejobs/types.go',
  'id': 'core-transcribe-cuemode-validate',
  'kind': 'replace',
  'new': 'return b.Transcribe != nil && (!b.Transcribe.CueMode || (!b.Transcribe.Stream && !b.Transcribe.VAD && b.Component.ID == "whisper-batch")) '
         '&& (b.Transcribe.Options == nil || b.Transcribe.Stream && b.Transcribe.Options.Validate() == nil) && b.Transcribe.EpisodeNumber > 0 && '
         'opaque(b.Transcribe.AssetID) && b.Transcribe.OffsetMS >= 0 && b.Transcribe.OffsetMS <= 86400000 && ((b.Transcribe.Stream && b.Component.ID '
         '== "whisper-stream") || (!b.Transcribe.Stream && b.Component.ID == "whisper-batch"))',
  'old': 'return b.Transcribe != nil && (b.Transcribe.Options == nil || b.Transcribe.Stream && b.Transcribe.Options.Validate() == nil) && '
         'b.Transcribe.EpisodeNumber > 0 && opaque(b.Transcribe.AssetID) && b.Transcribe.OffsetMS >= 0 && b.Transcribe.OffsetMS <= 86400000 && '
         '((b.Transcribe.Stream && b.Component.ID == "whisper-stream") || (!b.Transcribe.Stream && b.Component.ID == "whisper-batch"))',
  'route': 'core'},
 {'anchor': '\tStream        bool                  `json:"stream"`',
  'file': 'src/model_center/internal/integration/runtime_client.go',
  'id': 'core-int-transcribe-cuemode-field',
  'insert': '\tCueMode       bool                  `json:"cue_mode,omitempty"`',
  'kind': 'insert_after',
  'route': 'core'},
 {'file': 'src/model_center/internal/integration/runtime_client.go',
  'id': 'core-int-transcribe-cuemode-validate',
  'kind': 'replace',
  'new': 'return v != nil && (!v.CueMode || (!v.Stream && !v.VAD && b.Component.ID == "whisper-batch")) && (v.Options == nil || v.Stream && '
         'v.Options.Validate() == nil) && opaqueRuntimeID(v.AssetID) && v.EpisodeNumber > 0 && v.OffsetMS >= 0 && v.OffsetMS <= 86400000 && '
         '(v.Stream && b.Component.ID == "whisper-stream" || !v.Stream && b.Component.ID == "whisper-batch")',
  'old': 'return v != nil && (v.Options == nil || v.Stream && v.Options.Validate() == nil) && opaqueRuntimeID(v.AssetID) && v.EpisodeNumber > 0 && '
         'v.OffsetMS >= 0 && v.OffsetMS <= 86400000 && (v.Stream && b.Component.ID == "whisper-stream" || !v.Stream && b.Component.ID == '
         '"whisper-batch")',
  'route': 'core'},
 {'anchor': '\tStream        bool                  `json:"stream"`',
  'file': 'src/engine/modelclient/runtime_client.go',
  'id': 'core-mc-transcribe-cuemode-field',
  'insert': '\tCueMode       bool                  `json:"cue_mode,omitempty"`',
  'kind': 'insert_after',
  'route': 'core'},
 {'file': 'src/engine/modelclient/runtime_client.go',
  'id': 'core-mc-transcribe-cuemode-validate',
  'kind': 'replace',
  'new': 'return v != nil && (!v.CueMode || (!v.Stream && !v.VAD && b.Component.ID == "whisper-batch")) && (v.Options == nil || v.Stream && '
         'v.Options.Validate() == nil) && opaqueRuntimeID(v.AssetID) && v.EpisodeNumber > 0 && v.OffsetMS >= 0 && v.OffsetMS <= 86400000 && '
         '(v.Stream && b.Component.ID == "whisper-stream" || !v.Stream && b.Component.ID == "whisper-batch")',
  'old': 'return v != nil && (v.Options == nil || v.Stream && v.Options.Validate() == nil) && opaqueRuntimeID(v.AssetID) && v.EpisodeNumber > 0 && '
         'v.OffsetMS >= 0 && v.OffsetMS <= 86400000 && (v.Stream && b.Component.ID == "whisper-stream" || !v.Stream && b.Component.ID == '
         '"whisper-batch")',
  'route': 'core'},
 {'anchor': '\tThreads int    `json:"threads,omitempty"`',
  'file': 'src/model_center/internal/componentprotocol/protocol.go',
  'id': 'core-jobopt-cuemode-field',
  'insert': '\tCueMode bool   `json:"cue_mode,omitempty"`',
  'kind': 'insert_after',
  'route': 'core'},
 {'file': 'src/model_center/internal/componentprotocol/protocol.go',
  'id': 'core-jobopt-cuemode-validate',
  'kind': 'replace',
  'new': 'if req.Protocol != BatchHTTPv1 || !whisperBatchModels(req.Models) || req.Input.ReferencePath != "" || req.Options.Threads < 0 || '
         'req.Options.Threads > 256 || (req.Options.CueMode && req.Options.VAD) {',
  'old': 'if req.Protocol != BatchHTTPv1 || !whisperBatchModels(req.Models) || req.Input.ReferencePath != "" || req.Options.Threads < 0 || '
         'req.Options.Threads > 256 {',
  'route': 'core'},
 {'file': 'src/model_center/internal/shim/jobs.go',
  'id': 'core-shim-whisper-cuemode',
  'kind': 'replace',
  'new': '\t\tml := "1"\n'
         '\t\tif req.Options.CueMode {\n'
         '\t\t\tml = "60"\n'
         '\t\t}\n'
         '\t\targs = append(args, "-ml", ml, "-sow", "-ojf", "-of", filepath.Join(dir, "transcript"), "-np", "-ng")',
  'old': '\t\targs = append(args, "-ml", "1", "-sow", "-ojf", "-of", filepath.Join(dir, "transcript"), "-np", "-ng")',
  'route': 'core'},
 {'file': 'src/model_center/internal/runtimeadapter/whisper.go',
  'id': 'core-whisper-exec-cuemode-check',
  'kind': 'replace',
  'new': '\tinput := req.Body.Transcribe\n'
         '\tif input != nil && input.CueMode && (input.Stream || input.VAD) {\n'
         '\t\treturn runtimejobs.Result{}, errors.New("center_request_invalid")\n'
         '\t}\n'
         '\tif input == nil || input.EpisodeNumber < 1 ||',
  'old': '\tinput := req.Body.Transcribe\n\tif input == nil || input.EpisodeNumber < 1 ||',
  'route': 'core'},
 {'file': 'src/model_center/internal/runtimeadapter/whisper.go',
  'id': 'core-whisper-exec-cuemode-opt',
  'kind': 'replace',
  'new': '\t\tRequestID: req.RequestID,\n'
         '\t\tInput:     componentprotocol.JobInput{AudioPath: path},\n'
         '\t\tModels:    models,\n'
         '\t\tOptions:   componentprotocol.JobOptions{VAD: input.VAD, Threads: batchThreads(resolved.Manifest.Version), CueMode: input.CueMode},',
  'old': '\t\tRequestID: req.RequestID,\n'
         '\t\tInput:     componentprotocol.JobInput{AudioPath: path},\n'
         '\t\tModels:    models,\n'
         '\t\tOptions:   componentprotocol.JobOptions{VAD: input.VAD, Threads: batchThreads(resolved.Manifest.Version)},',
  'route': 'core'},
 {'file': 'src/model_center/external/whisper/batch/main.cpp',
  'id': 'cue-cpp-batchargs-struct',
  'kind': 'replace',
  'new': 'struct BatchArgs { std::string model, wav, output; bool vad; std::string vad_model; int threads; bool cue_mode; int max_len; bool '
         'split_on_word; };',
  'old': 'struct BatchArgs { std::string model, wav, output; bool vad; std::string vad_model; int threads; };',
  'route': 'core'},
 {'file': 'src/model_center/external/whisper/batch/main.cpp',
  'id': 'cue-cpp-args-pairs',
  'kind': 'replace',
  'new': '    for (auto pair : {std::pair<int,const char *>{9,"-ml"},{11,"-sow"},{12,"-ojf"},{13,"-of"},{15,"-np"},{16,"-ng"}}) {\n'
         '        require(std::string(argv[pair.first-shift]) == pair.second, "arguments");\n'
         '    }\n'
         '    const std::string ml_mode(argv[10-shift]);\n'
         '    require(ml_mode == "1" || ml_mode == "60", "arguments");\n'
         '    const bool cue_mode = ml_mode == "60";',
  'old': '    for (auto pair : {std::pair<int,const char *>{9,"-ml"},{10,"1"},{11,"-sow"},{12,"-ojf"},{13,"-of"},{15,"-np"},{16,"-ng"}}) {\n'
         '        require(std::string(argv[pair.first-shift]) == pair.second, "arguments");\n'
         '    }',
  'route': 'core'},
 {'file': 'src/model_center/external/whisper/batch/main.cpp',
  'id': 'cue-cpp-args-return',
  'kind': 'replace',
  'new': '    if (cue_mode) require(!vad, "arguments");\n'
         '    return {argv[2],argv[4],argv[14-shift],vad,vad ? argv[19-shift] : "",threads,cue_mode,cue_mode?60:1,!cue_mode};',
  'old': '    return {argv[2],argv[4],argv[14-shift],vad,vad ? argv[19-shift] : "",threads};',
  'route': 'core'},
 {'file': 'src/model_center/external/whisper/batch/main.cpp',
  'id': 'cue-cpp-params',
  'kind': 'replace',
  'new': '        p.token_timestamps=true; p.max_len=args.max_len; p.split_on_word=args.split_on_word; p.vad=false;',
  'old': '        p.token_timestamps=true; p.max_len=1; p.split_on_word=true; p.vad=false;',
  'route': 'core'},
 {'file': 'src/model_center/external/whisper/batch/main.cpp',
  'id': 'cue-cpp-loop',
  'kind': 'replace',
  'new': '            int count=args.vad ? whisper_full_n_segments_from_state(state.get()) : whisper_full_n_segments(ctx.get());\n'
         '            if (args.cue_mode) {\n'
         '                for(int s=0;s<count;++s) {\n'
         '                    std::string seg_text; int64_t seg_from=-1, seg_to=-1;\n'
         '                    int n=whisper_full_n_tokens(ctx.get(),s);\n'
         '                    for(int t=0;t<n;++t) {\n'
         '                        auto td=whisper_full_get_token_data(ctx.get(),s,t);\n'
         '                        if(td.id>=whisper_token_eot(ctx.get())) continue;\n'
         '                        auto piece=whisper_full_get_token_text(ctx.get(),s,t);\n'
         '                        auto trim=compact(piece);\n'
         '                        if(trim.empty() || (trim.rfind("<|",0)==0 && trim.size()>=4 && trim.substr(trim.size()-2)=="|>") || '
         '(trim.rfind("[_",0)==0 && (int)trim.back()==93 continue;\n'
         '                        int64_t f=(int64_t)std::llround(td.t0*10.0), to=(int64_t)std::llround(td.t1*10.0);\n'
         '                        if(to<=f) to=f+10;\n'
         '                        if(seg_from<0) seg_from=f;\n'
         '                        seg_to=to;\n'
         '                        seg_text+=piece;\n'
         '                        budget+=piece.size()+160;\n'
         '                        require(budget<=batch_limit/2,"output_limit");\n'
         '                    }\n'
         '                    if(seg_from<0 || seg_to<=seg_from || compact(seg_text).empty()) continue;\n'
         '                    J one_tok=J::array({{{"text",seg_text},{"offsets",{{"from",seg_from},{"to",seg_to}}}}});\n'
         '                    doc["transcription"].push_back({{"text",seg_text},{"offsets",{{"from",seg_from},{"to",seg_to}}},{"tokens",one_tok}});\n'
         '                }\n'
         '            } else {\n'
         '            TokenAccumulator tokens{J::array(),"","",-1,-1,args.vad,range,0,static_cast<int64_t>(audio.size()),0,candidate_end};\n'
         '            for(int s=0;s<count;++s) {\n'
         '                int n=args.vad ? whisper_full_n_tokens_from_state(state.get(),s) : whisper_full_n_tokens(ctx.get(),s);\n'
         '                for(int t=0;t<n;++t) {\n'
         '                    auto td=args.vad ? whisper_full_get_token_data_from_state(state.get(),s,t) : '
         'whisper_full_get_token_data(ctx.get(),s,t);\n'
         '                    if(td.id>=whisper_token_eot(ctx.get())) continue;\n'
         '                    auto piece=args.vad ? whisper_full_get_token_text_from_state(ctx.get(),state.get(),s,t) : '
         'whisper_full_get_token_text(ctx.get(),s,t);\n'
         '                    batch_token(tokens,piece,td.t0,td.t1);\n'
         '                }\n'
         '            }\n'
         '            batch_finish(doc,tokens,budget);\n'
         '            }',
  'old': '            TokenAccumulator tokens{J::array(),"","",-1,-1,args.vad,range,0,static_cast<int64_t>(audio.size()),0,candidate_end};\n'
         '            int count=args.vad ? whisper_full_n_segments_from_state(state.get()) : whisper_full_n_segments(ctx.get());\n'
         '            for(int s=0;s<count;++s) {\n'
         '                int n=args.vad ? whisper_full_n_tokens_from_state(state.get(),s) : whisper_full_n_tokens(ctx.get(),s);\n'
         '                for(int t=0;t<n;++t) {\n'
         '                    auto td=args.vad ? whisper_full_get_token_data_from_state(state.get(),s,t) : '
         'whisper_full_get_token_data(ctx.get(),s,t);\n'
         '                    if(td.id>=whisper_token_eot(ctx.get())) continue;\n'
         '                    auto piece=args.vad ? whisper_full_get_token_text_from_state(ctx.get(),state.get(),s,t) : '
         'whisper_full_get_token_text(ctx.get(),s,t);\n'
         '                    batch_token(tokens,piece,td.t0,td.t1);\n'
         '                }\n'
         '            }\n'
         '            batch_finish(doc,tokens,budget);',
  'route': 'core'},
 {'anchor': 'assert(flex.model=="model" && flex.wav=="audio" && flex.output=="output" && !flex.vad && flex.threads==0);',
  'file': 'src/model_center/external/whisper/batch/batch_test.cpp',
  'id': 'cue-cpp-test',
  'insert': 'const char * cue_args[]={"whisper-batch","-m","model","-f","audio","-l","zh","-ml","60","-sow","-ojf","-of","output","-np","-ng"};\n'
            '    auto cue_p=batch_args(15,const_cast<char **>(cue_args)); assert(cue_p.cue_mode && cue_p.max_len==60 && !cue_p.split_on_word);\n'
            '    assert(parsed.cue_mode==false && parsed.max_len==1 && parsed.split_on_word);\n'
            '    const char * cue_bad[]={"whisper-batch","-m","model","-f","audio","-l","zh","-ml","30","-sow","-ojf","-of","output","-np","-ng"};\n'
            '    rejects([&]{batch_args(15,const_cast<char **>(cue_bad));});',
  'kind': 'insert_after',
  'route': 'core'}])

CORE_NEW_FILES = [
    f"{MC}/internal/componentprotocol/dialect.go",
    f"{MC}/internal/registry/dialect_known.go",
    f"{MC}/internal/integration/runtime_dialect_types.go",
    f"{ENG_MC}/runtime_dialect_types.go",
    f"{MC}/internal/runtimejobs/dialect_contract.go",
    f"{MC}/cmd/apexgod-model-center/dialect_registrations.go",
    f"{MC}/internal/runtimeadapter/dialect_common.go",
    f"{MC}/internal/componentclient/dialect.go",
    f"{MC}/internal/shim/dialect.go",
    f"{MC}/cmd/dialect-runtime/main.go",
    f"{MC}/internal/integration/runtime_dialect_test.go",
    "src/engine/internal/dialect/pipeline.go",
    "src/engine/internal/dialect/run.go",
    "src/engine/internal/dialect/segment_test.go",
    "src/engine/cmd/dialect-cli/main.go",
    "src/model_center/cmd/apexgod-model-center/dialect_ledger_test.go",
]

ROUTES = {
    "s2s": {
        "title": "方案一：语音到语音直接口音与风格迁移（Seed-VC V2 convert_style）",
        "models": ["seed-vc-v2", "seed-vc-v2-astral", "hubert-large-ll60k", "whisper-small-bpe", "py-runtime-s2s"],
        "components": ["dialect-s2s-runner"],
        "scenes": ["dialect.s2s"],
        "protocols": ["dialect_s2s/v1"],
        "component_dirs": ["dialect-s2s-runner"],
        "model_dirs": ["seed-vc-v2", "seed-vc-v2-astral", "hubert-large-ll60k", "whisper-small-bpe", "py-runtime-s2s"],
        "venv_dirs": ["venvs/s2s"],
        "new_files": [
            f"{MC}/internal/componentprotocol/dialect_engine_s2s.go",
            f"{MC}/internal/registry/dialect_ids_s2s.go",
            f"{MC}/internal/components/dialect_ids_s2s.go",
            f"{MC}/internal/integration/runtime_dialect_s2s.go",
            f"{ENG_MC}/runtime_dialect_s2s.go",
            f"{MC}/internal/runtimejobs/dialect_contract_s2s.go",
            f"{MC}/cmd/apexgod-model-center/catalog_dialect_s2s.go",
            f"{MC}/internal/runtimeadapter/dialect_audio_s2s.go",
            f"{MC}/internal/runtimejobs/dialect_contract_s2s_test.go",
            "src/engine/internal/dialect/route_s2s.go",
        ],
        "reused_existing_models": ["campplus（CAMPPlus 风格编码）", "demucs（timbre.separate 人声分离）", "whisper-asr（highlight.transcribe 分段定位）"],
    },
    "cosy3": {
        "title": "方案二：ASR 保留台词 + CosyVoice3 方言指令克隆配音（instruct2 + 原说话人声纹）",
        "models": ["cosyvoice3", "cosyvoice3-blanken", "py-runtime-cosy3"],
        "components": ["dialect-cosy3-runner"],
        "scenes": ["dialect.tts-clone"],
        "protocols": ["dialect_tts_clone/v1"],
        "component_dirs": ["dialect-cosy3-runner"],
        "model_dirs": ["cosyvoice3", "cosyvoice3-blanken", "py-runtime-cosy3"],
        "venv_dirs": ["venvs/cosy3"],
        "new_files": [
            f"{MC}/internal/componentprotocol/dialect_engine_cosy3.go",
            f"{MC}/internal/registry/dialect_ids_cosy3.go",
            f"{MC}/internal/components/dialect_ids_cosy3.go",
            f"{MC}/internal/integration/runtime_dialect_cosy3.go",
            f"{ENG_MC}/runtime_dialect_cosy3.go",
            f"{MC}/internal/runtimejobs/dialect_contract_cosy3.go",
            f"{MC}/cmd/apexgod-model-center/catalog_dialect_cosy3.go",
            f"{MC}/internal/runtimeadapter/dialect_audio_cosy3.go",
            f"{MC}/internal/runtimejobs/dialect_contract_cosy3_test.go",
            "src/engine/internal/dialect/route_cosy3.go",
        ],
        "reused_existing_models": ["demucs（timbre.separate 人声分离）", "whisper-asr（highlight.transcribe 转写与分段）"],
    },
    "qwen3tts": {
        "title": "方案三：ASR + LLM 方言词汇/句式改写（dialect.rewrite 复用 llama）+ Qwen3-TTS 原生方言音色（Eric/Dylan）配音",
        "models": ["qwen3-tts-cv", "qwen3-tts-codec", "py-runtime-qwen3"],
        "components": ["dialect-qwen3-runner"],
        "scenes": ["dialect.tts-native", "dialect.rewrite"],
        "protocols": ["dialect_tts_native/v1"],
        "component_dirs": ["dialect-qwen3-runner"],
        "model_dirs": ["qwen3-tts-cv", "qwen3-tts-codec", "py-runtime-qwen3"],
        "venv_dirs": ["venvs/qwen3"],
        "new_files": [
            f"{MC}/internal/componentprotocol/dialect_engine_qwen3tts.go",
            f"{MC}/internal/registry/dialect_ids_qwen3tts.go",
            f"{MC}/internal/components/dialect_ids_qwen3tts.go",
            f"{MC}/internal/integration/runtime_dialect_qwen3tts.go",
            f"{ENG_MC}/runtime_dialect_qwen3tts.go",
            f"{MC}/internal/runtimejobs/dialect_contract_qwen3tts.go",
            f"{MC}/cmd/apexgod-model-center/catalog_dialect_qwen3tts.go",
            f"{MC}/internal/runtimeadapter/dialect_audio_qwen3tts.go",
            f"{MC}/internal/runtimeadapter/dialect_rewrite_qwen3tts.go",
            f"{MC}/internal/runtimeadapter/dialect_rewrite_qwen3tts_test.go",
            f"{MC}/internal/runtimejobs/dialect_contract_qwen3tts_test.go",
            "src/engine/internal/dialect/route_qwen3tts.go",
            "src/model_center/external/dialect/qwen3tts/worker_sc_source.py",
        ],
        "reused_existing_models": ["local-text（llama-runtime 跑 Qwen2.5 GGUF 做方言改写）", "demucs（timbre.separate 人声分离）", "whisper-asr（highlight.transcribe 转写）"],
    },
    "scclone": {
        "title": "川话保音色路线一：LLM川话改写（dialect.rewrite）+ CosyVoice3 每句原人声音色克隆（非邻句污染切片提示音）",
        "models": [],
        "components": [],
        "scenes": [],
        "protocols": [],
        "component_dirs": [],
        "model_dirs": [],
        "venv_dirs": [],
        "new_files": [
            "src/engine/internal/dialect/route_scclone.go",
        ],
        "uses_models": ["cosyvoice3", "cosyvoice3-blanken"],
        "uses_model_dirs": ["cosyvoice3", "cosyvoice3-blanken"],
        "uses_venvs": ["venvs/cosy3"],
        "code_deps": ["qwen3tts", "cosy3"],
        "reused_existing_models": [
            "cosyvoice3、cosyvoice3-blanken（跨路线共享 cosy3 路线权重，非新增模型）",
            "local-text（dialect.rewrite 复用既有 llama 运行时）",
            "demucs、whisper-asr（复用既有分离与转写模型）",
        ],
    },
    "scseedvc": {
        "title": "川话保音色路线二：LLM川话改写 + Qwen3-TTS方言标签源合成 → Seed-VC V2 纯音色转换（去AR风格迁移，convert_style=False）",
        "models": ["py-runtime-scseed-src", "py-runtime-scseed-vc"],
        "components": ["dialect-scseed-src-runner", "dialect-scseed-vc-runner"],
        "scenes": ["dialect.tts-scseed-src", "dialect.vc-scseed"],
        "protocols": ["dialect_scseed_src/v1", "dialect_scseed_vc/v1"],
        "component_dirs": ["dialect-scseed-src-runner", "dialect-scseed-vc-runner"],
        "model_dirs": ["py-runtime-scseed-src", "py-runtime-scseed-vc"],
        "venv_dirs": [],
        "new_files": [
            "src/model_center/internal/registry/dialect_ids_scseedvc.go",
            "src/model_center/internal/components/dialect_ids_scseedvc.go",
            "src/model_center/internal/integration/runtime_dialect_scseedvc.go",
            "src/engine/modelclient/runtime_dialect_scseedvc.go",
            "src/model_center/internal/runtimejobs/dialect_contract_scseedvc.go",
            "src/model_center/cmd/apexgod-model-center/catalog_dialect_scseedvc.go",
            "src/model_center/internal/runtimeadapter/dialect_audio_scseedvc.go",
            "src/model_center/internal/runtimejobs/dialect_contract_scseedvc_test.go",
            "src/engine/internal/dialect/route_scseedvc.go",
            "src/model_center/external/dialect/scseedvc/worker_vc.py",
        ],
        "uses_models": [
            "qwen3-tts-cv", "qwen3-tts-codec",
            "seed-vc-v2", "seed-vc-v2-astral", "hubert-large-ll60k", "whisper-small-bpe",
            "campplus",
        ],
        "uses_model_dirs": [
            "qwen3-tts-cv", "qwen3-tts-codec",
            "seed-vc-v2", "seed-vc-v2-astral", "hubert-large-ll60k", "whisper-small-bpe",
        ],
        "uses_venvs": ["venvs/qwen3", "venvs/s2s"],
        "code_deps": ["qwen3tts", "s2s"],
        "reused_existing_models": [
            "qwen3-tts-cv、qwen3-tts-codec（跨路线共享 qwen3tts 路线权重）",
            "seed-vc-v2、seed-vc-v2-astral、hubert-large-ll60k、whisper-small-bpe（跨路线共享 s2s 路线权重）",
            "campplus（复用模型中心既有模型）",
            "local-text、demucs、whisper-asr（复用模型中心既有模型）",
            "本路线仅新增 py-runtime-scseed-src / py-runtime-scseed-vc 运行时描述，不新增权重文件、不新建 venv",
        ],
    },
    "sccosyvc": {
        "title": "川话保音色路线三：LLM川话改写 + Qwen3-TTS方言标签源合成 → CosyVoice3 Flow 纯音色转换（frontend_vc + token2wav）",
        "models": ["py-runtime-sccosy-src", "py-runtime-sccosy-vc"],
        "components": ["dialect-sccosy-src-runner", "dialect-sccosy-vc-runner"],
        "scenes": ["dialect.tts-sccosy-src", "dialect.vc-sccosy"],
        "protocols": ["dialect_sccosy_src/v1", "dialect_sccosy_vc/v1"],
        "component_dirs": ["dialect-sccosy-src-runner", "dialect-sccosy-vc-runner"],
        "model_dirs": ["py-runtime-sccosy-src", "py-runtime-sccosy-vc"],
        "venv_dirs": [],
        "new_files": [
            "src/model_center/internal/registry/dialect_ids_sccosyvc.go",
            "src/model_center/internal/components/dialect_ids_sccosyvc.go",
            "src/model_center/internal/integration/runtime_dialect_sccosyvc.go",
            "src/engine/modelclient/runtime_dialect_sccosyvc.go",
            "src/model_center/internal/runtimejobs/dialect_contract_sccosyvc.go",
            "src/model_center/cmd/apexgod-model-center/catalog_dialect_sccosyvc.go",
            "src/model_center/internal/runtimeadapter/dialect_audio_sccosyvc.go",
            "src/model_center/internal/runtimejobs/dialect_contract_sccosyvc_test.go",
            "src/engine/internal/dialect/route_sccosyvc.go",
            "src/model_center/external/dialect/sccosyvc/worker_vc.py",
        ],
        "uses_models": ["qwen3-tts-cv", "qwen3-tts-codec", "cosyvoice3", "cosyvoice3-blanken"],
        "uses_model_dirs": ["qwen3-tts-cv", "qwen3-tts-codec", "cosyvoice3", "cosyvoice3-blanken"],
        "uses_venvs": ["venvs/qwen3", "venvs/cosy3"],
        "code_deps": ["qwen3tts", "cosy3"],
        "reused_existing_models": [
            "qwen3-tts-cv、qwen3-tts-codec（跨路线共享 qwen3tts 路线权重）",
            "cosyvoice3、cosyvoice3-blanken（跨路线共享 cosy3 路线权重）",
            "local-text、demucs、whisper-asr（复用模型中心既有模型）",
            "本路线仅新增 py-runtime-sccosy-src / py-runtime-sccosy-vc 运行时描述，不新增权重文件、不新建 venv",
        ],
    },
    "ming3": {
        "title": "川话保音色新路线：LLM川话改写 + Ming-3.0-tts-0.5B（MIT）DIALECT chuanyu方言控制 + CAM++纯音色嵌入克隆（44.1kHz原生）",
        "models": ["ming3-tts-05b", "py-runtime-ming3"],
        "components": ["dialect-ming3-runner"],
        "scenes": ["dialect.tts-ming3"],
        "protocols": ["dialect_tts_ming3/v1"],
        "component_dirs": ["dialect-ming3-runner"],
        "model_dirs": ["ming3-tts-05b", "py-runtime-ming3"],
        "venv_dirs": ["venvs/ming3"],
        "uses_models": [],
        "uses_model_dirs": [],
        "uses_component_dirs": [],
        "uses_venvs": [],
        "code_deps": ["qwen3tts"],
        "new_files": [
            f"{MC}/internal/componentprotocol/dialect_engine_ming3.go",
            f"{MC}/internal/registry/dialect_ids_ming3.go",
            f"{MC}/internal/components/dialect_ids_ming3.go",
            f"{MC}/internal/integration/runtime_dialect_ming3.go",
            f"{ENG_MC}/runtime_dialect_ming3.go",
            f"{MC}/internal/runtimejobs/dialect_contract_ming3.go",
            f"{MC}/internal/runtimejobs/dialect_contract_ming3_test.go",
            f"{MC}/internal/runtimeadapter/dialect_audio_ming3.go",
            f"{MC}/cmd/apexgod-model-center/catalog_dialect_ming3.go",
            "src/engine/internal/dialect/route_ming3.go",
            "src/model_center/external/dialect/ming3/worker.py",
        ],
        "reused_existing_models": [
            "local-text（复用 dialect.rewrite 场景跑 Qwen2.5 GGUF 做川话改写，归属 qwen3tts 路线）",
            "demucs、whisper-asr、whisper-vad（复用模型中心基线既有模型，不归属任何方言实验路线）",
        ],
    },
}


ROUTES["soulx"] = {
    "title": "川话保音色五：LLM川话改写 + SoulX-Podcast-1.7B-dialect（Apache-2.0）<|Sichuan|>跨方言CoT桥接克隆原声prompt音色（24kHz合成→44.1kHz时间轴）",
    "models": ["soulx-podcast-dialect", "s3speech-codec", "py-runtime-soulx"],
    "components": ["dialect-soulx-runner"],
    "scenes": ["dialect.tts-soulx"],
    "protocols": ["dialect_tts_soulx/v1"],
    "component_dirs": ["dialect-soulx-runner"],
    "model_dirs": ["soulx-podcast-dialect", "s3speech-codec", "py-runtime-soulx"],
    "venv_dirs": ["venvs/soulx"],
    "uses_models": [],
    "uses_model_dirs": [],
    "uses_component_dirs": [],
    "uses_venvs": [],
    "code_deps": ["qwen3tts"],
    "new_files": [
        f"{MC}/internal/componentprotocol/dialect_engine_soulx.go",
        f"{MC}/internal/registry/dialect_ids_soulx.go",
        f"{MC}/internal/components/dialect_ids_soulx.go",
        f"{MC}/internal/integration/runtime_dialect_soulx.go",
        f"{ENG_MC}/runtime_dialect_soulx.go",
        f"{MC}/internal/runtimejobs/dialect_contract_soulx.go",
        f"{MC}/internal/runtimejobs/dialect_contract_soulx_test.go",
        f"{MC}/internal/runtimeadapter/dialect_audio_soulx.go",
        f"{MC}/cmd/apexgod-model-center/catalog_dialect_soulx.go",
        "src/engine/internal/dialect/route_soulx.go",
        "src/model_center/external/dialect/soulx/worker.py",
    ],
    "reused_existing_models": [
        "local-text（复用 dialect.rewrite 场景做川话台词改写，代码依赖 qwen3tts 路线注册的改写场景）",
        "demucs、whisper-asr、whisper-vad（复用模型中心基线既有模型，不归属任何方言实验路线）",
    ],
}
HOOKS.append({
    "kind": "insert_after",
    "route": "soulx",
    "file": f"{MC}/cmd/dialect-runtime/main.go",
    "id": "soulx-supervisor-profile",
    "anchor": "\t// dialect-hook:end:ming3-supervisor-profile",
    "insert": '\t"dialect-soulx-runner": {id: "dialect-soulx-runner", version: "1.0.0-dialect-soulx-cuda", protocol: "dialect_tts_soulx/v1", engine: "soulx-podcast"},',
})


ROUTES["voxcpm"] = {
    "title": "川话保音色六（网络突破新模型）：LLM川话改写 + VoxCPM2（Apache-2.0）原生(四川话)指令可控克隆 + 48kHz 高保真原声参考",
    "models": ["voxcpm2", "py-runtime-voxcpm"],
    "components": ["dialect-voxcpm-runner"],
    "scenes": ["dialect.tts-voxcpm"],
    "protocols": ["dialect_tts_voxcpm/v1"],
    "component_dirs": ["dialect-voxcpm-runner"],
    "model_dirs": ["voxcpm2", "py-runtime-voxcpm"],
    "venv_dirs": ["venvs/voxcpm"],
    "uses_models": [],
    "uses_model_dirs": [],
    "uses_component_dirs": [],
    "uses_venvs": [],
    "code_deps": ["qwen3tts"],
    "new_files": [
        f"{MC}/internal/componentprotocol/dialect_engine_voxcpm.go",
        f"{MC}/internal/registry/dialect_ids_voxcpm.go",
        f"{MC}/internal/components/dialect_ids_voxcpm.go",
        f"{MC}/internal/integration/runtime_dialect_voxcpm.go",
        f"{ENG_MC}/runtime_dialect_voxcpm.go",
        f"{MC}/internal/runtimejobs/dialect_contract_voxcpm.go",
        f"{MC}/internal/runtimejobs/dialect_contract_voxcpm_test.go",
        f"{MC}/internal/runtimeadapter/dialect_audio_voxcpm.go",
        f"{MC}/cmd/apexgod-model-center/catalog_dialect_voxcpm.go",
        "src/engine/internal/dialect/route_voxcpm.go",
        "src/model_center/external/dialect/voxcpm/worker.py",
    ],
    "reused_existing_models": [
        "local-text（复用 dialect.rewrite 场景做川话台词改写，代码依赖 qwen3tts 路线注册的改写场景）",
        "demucs、whisper-asr、whisper-vad（复用模型中心基线既有模型，不归属任何方言实验路线）",
    ],
}
HOOKS.append({
    "kind": "insert_after",
    "route": "voxcpm",
    "file": f"{MC}/cmd/dialect-runtime/main.go",
    "id": "voxcpm-supervisor-profile",
    "anchor": "\t// dialect-hook:end:soulx-supervisor-profile",
    "insert": '\t"dialect-voxcpm-runner": {id: "dialect-voxcpm-runner", version: "1.0.0-dialect-voxcpm-cuda", protocol: "dialect_tts_voxcpm/v1", engine: "voxcpm2"},',
})


ROUTES["vevo2"] = {
    "title": "川话保音色七（解耦风格音色）：LLM川话改写 + Vevo2（CC BY-NC-ND 4.0 非商业研究）川话风格参考与原声音色解耦合成",
    "models": [
        "vevo2-ar", "vevo2-fm", "vevo2-cs-tok", "vevo2-pr-tok",
        "vevo2-vocoder", "vevo2-whisper", "vevo2-sc-style", "py-runtime-vevo2",
    ],
    "components": ["dialect-vevo2-runner"],
    "scenes": ["dialect.tts-vevo2"],
    "protocols": ["dialect_tts_vevo2/v1"],
    "component_dirs": ["dialect-vevo2-runner"],
    "model_dirs": [
        "vevo2-ar", "vevo2-fm", "vevo2-cs-tok", "vevo2-pr-tok",
        "vevo2-vocoder", "vevo2-whisper", "vevo2-sc-style", "py-runtime-vevo2",
    ],
    "venv_dirs": ["venvs/vevo2"],
    "uses_models": [],
    "uses_model_dirs": [],
    "uses_component_dirs": [],
    "uses_venvs": [],
    "code_deps": ["qwen3tts"],
    "new_files": [
        f"{MC}/internal/componentprotocol/dialect_engine_vevo2.go",
        f"{MC}/internal/registry/dialect_ids_vevo2.go",
        f"{MC}/internal/components/dialect_ids_vevo2.go",
        f"{MC}/internal/integration/runtime_dialect_vevo2.go",
        f"{ENG_MC}/runtime_dialect_vevo2.go",
        f"{MC}/internal/runtimejobs/dialect_contract_vevo2.go",
        f"{MC}/internal/runtimejobs/dialect_contract_vevo2_test.go",
        f"{MC}/internal/runtimeadapter/dialect_audio_vevo2.go",
        f"{MC}/cmd/apexgod-model-center/catalog_dialect_vevo2.go",
        "src/engine/internal/dialect/route_vevo2.go",
        "src/model_center/external/dialect/vevo2/worker.py",
    ],
    "reused_existing_models": [
        "local-text（复用 dialect.rewrite 场景做川话台词改写，代码依赖 qwen3tts 路线注册的改写场景）",
        "demucs、whisper-asr、whisper-vad（复用模型中心基线既有模型，不归属任何方言实验路线）",
        "新增独立 venvs/vevo2 运行环境；权重 RMSnow/Vevo2 为 CC BY-NC-ND 4.0 仅限非商业研究",
    ],
}
HOOKS.extend([
    ia("vevo2", f"{MC}/cmd/dialect-runtime/main.go", "vevo2-supervisor-profile",
       "\t// dialect-hook:end:voxcpm-supervisor-profile",
       '\t"dialect-vevo2-runner": {id: "dialect-vevo2-runner", version: "1.0.0-dialect-vevo2-cuda", protocol: "dialect_tts_vevo2/v1", engine: "vevo2"},'),
    rep("vevo2", "src/model_center/external/dialect/build_components.py", "vevo2-build-spec",
        '''            "extra_build": [
                {
                    "name": "OpenBMB/VoxCPM",
                    "version": "VoxCPM2-main-local-pinned",
                    "license": "Apache-2.0",
                },
            ],
        },
    ]''',
        '''            "extra_build": [
                {
                    "name": "OpenBMB/VoxCPM",
                    "version": "VoxCPM2-main-local-pinned",
                    "license": "Apache-2.0",
                },
            ],
        },
        {
            "id": "dialect-vevo2-runner",
            "model_refs": [
                "vevo2-ar", "vevo2-fm", "vevo2-cs-tok", "vevo2-pr-tok",
                "vevo2-vocoder", "vevo2-whisper", "vevo2-sc-style",
            ],
            "worker": SCRIPT_DIR / "vevo2" / "worker.py",
            "vendors": [
                (src_root.parents[1] / "vendor_src" / "amphion_vevo2" / "models", "models"),
                (src_root.parents[1] / "vendor_src" / "whisper_pkg" / "whisper", "whisper"),
            ],
            "licenses": [
                (src_root.parents[1] / "vendor_src" / "Amphion-LICENSE.txt", "Amphion-MIT-LICENSE.txt"),
                (src_root / "whisper-20240930" / "LICENSE", "Whisper-MIT-LICENSE.txt"),
            ],
            "extra_build": [
                {
                    "name": "RMSnow/Vevo2",
                    "version": "RMSnow-Vevo2-local-pinned",
                    "license": "CC-BY-NC-ND-4.0",
                },
                {
                    "name": "funaudio-venus/Amphion",
                    "version": "Amphion-main-local-pinned",
                    "license": "MIT",
                },
                {
                    "name": "openai/whisper",
                    "version": "20240930",
                    "license": "MIT",
                },
            ],
        },
    ]'''),
    rep("vevo2", "src/model_center/external/dialect/run_benchmark.py", "vevo2-bench-all-sc-routes",
        'ALL_SC_ROUTES = ("s2s", "cosy3", "qwen3tts", "scclone", "scseedvc", "sccosyvc", "ming3", "soulx", "voxcpm")',
        'ALL_SC_ROUTES = ("s2s", "cosy3", "qwen3tts", "scclone", "scseedvc", "sccosyvc", "ming3", "soulx", "voxcpm", "vevo2")'),
    rep("vevo2", "src/model_center/external/dialect/summarize_benchmark.py", "vevo2-summary-all-sc-routes",
        'ALL_SC_ROUTES = ("s2s", "cosy3", "qwen3tts", "scclone", "scseedvc", "sccosyvc", "ming3", "soulx", "voxcpm")',
        'ALL_SC_ROUTES = ("s2s", "cosy3", "qwen3tts", "scclone", "scseedvc", "sccosyvc", "ming3", "soulx", "voxcpm", "vevo2")'),
    rep("vevo2", "src/model_center/external/dialect/summarize_benchmark.py", "vevo2-summary-route-name",
        '    "voxcpm": "川话保音色六（网络突破新模型）：LLM川话改写 + VoxCPM2原生川话指令克隆",',
        '    "voxcpm": "川话保音色六（网络突破新模型）：LLM川话改写 + VoxCPM2原生川话指令克隆",\n    "vevo2": "川话保音色七（解耦风格音色，CC BY-NC-ND 4.0 研究）：LLM川话改写 + Vevo2川话风格×原声音色解耦",'),
])


def gofmt_text(content: str) -> str:
    proc = subprocess.run([GOFMT], input=content.encode("utf-8"), capture_output=True)
    if proc.returncode != 0:
        raise RuntimeError(f"gofmt failed: {proc.stderr.decode('utf-8', 'replace')}")
    return proc.stdout.decode("utf-8")


def read_text(p: Path) -> str:
    with open(p, "r", encoding="utf-8", newline="") as f:
        return f.read()


def write_text(p: Path, s: str) -> None:
    p.write_text(s, encoding="utf-8", newline="\n")


# Keep cue-cpp-loop replacement in exact sync with verified main.cpp block
_CUE_LOOP_NEW_SYNC = '            int count=args.vad ? whisper_full_n_segments_from_state(state.get()) : whisper_full_n_segments(ctx.get());\n            if (args.cue_mode) {\n                std::vector<std::string> cue_text(count);\n                std::vector<int64_t> cue_from(count,-1), cue_to(count,-1);\n                std::string frag; int64_t frag_f=-1, frag_to=-1; int cur_s=0;\n                for(int s=0;s<count;++s) {\n                    int n=whisper_full_n_tokens(ctx.get(),s);\n                    for(int t=0;t<n;++t) {\n                        auto td=whisper_full_get_token_data(ctx.get(),s,t);\n                        if(td.id>=whisper_token_eot(ctx.get())) continue;\n                        const std::string piece=whisper_full_get_token_text(ctx.get(),s,t);\n                        if(piece.empty()) continue;\n                        int64_t f=(int64_t)std::llround(td.t0*10.0), to=(int64_t)std::llround(td.t1*10.0);\n                        if(to<=f) to=f+10;\n                        if(frag.empty()) { frag_f=f; frag_to=to; cur_s=s; } else { frag_to=std::max(frag_to,to); }\n                        frag+=piece;\n                        auto st=utf8_status(frag);\n                        if(st==UTF8::invalid) { frag.clear(); continue; }\n                        if(st==UTF8::incomplete) continue;\n                        std::string group=frag; frag.clear();\n                        auto trim=compact(group);\n                        if(trim.empty() || (trim.rfind("<|",0)==0 && trim.size()>=4 && trim.substr(trim.size()-2)=="|>") || (trim.rfind("[_",0)==0 && (int)trim.back()==93)) continue;\n                        cue_text[cur_s]+=group;\n                        if(cue_from[cur_s]<0) cue_from[cur_s]=frag_f;\n                        cue_to[cur_s]=frag_to;\n                        budget+=group.size()+160;\n                        require(budget<=batch_limit/2,"output_limit");\n                    }\n                }\n                int64_t prev_to=0, dur_ms=(int64_t)(audio.size()*1000/rate);\n                for(int s=0;s<count;++s) {\n                    if(cue_from[s]<0 || compact(cue_text[s]).empty()) continue;\n                    int64_t f0=std::max(prev_to,cue_from[s]);\n                    int64_t t0=std::max(f0+10,cue_to[s]);\n                    t0=std::min(t0,dur_ms);\n                    if(f0>=t0) continue;\n                    prev_to=t0;\n                    J one_tok=J::array({{{"text",cue_text[s]},{"offsets",{{"from",f0},{"to",t0}}}}});\n                    doc["transcription"].push_back({{"text",cue_text[s]},{"offsets",{{"from",f0},{"to",t0}}},{"tokens",one_tok}});\n                }\n            } else {\n            TokenAccumulator tokens{J::array(),"","",-1,-1,args.vad,range,0,static_cast<int64_t>(audio.size()),0,candidate_end};\n            int count=args.vad ? whisper_full_n_segments_from_state(state.get()) : whisper_full_n_segments(ctx.get());\n            for(int s=0;s<count;++s) {\n                int n=args.vad ? whisper_full_n_tokens_from_state(state.get(),s) : whisper_full_n_tokens(ctx.get(),s);\n                for(int t=0;t<n;++t) {\n                    auto td=args.vad ? whisper_full_get_token_data_from_state(state.get(),s,t) : whisper_full_get_token_data(ctx.get(),s,t);\n                    if(td.id>=whisper_token_eot(ctx.get())) continue;\n                    auto piece=args.vad ? whisper_full_get_token_text_from_state(ctx.get(),state.get(),s,t) : whisper_full_get_token_text(ctx.get(),s,t);\n                    batch_token(tokens,piece,td.t0,td.t1);\n                }\n            }\n            batch_finish(doc,tokens,budget);\n            }'
for _it in HOOKS:
    if _it.get('id') == 'cue-cpp-loop':
        _it['new'] = _CUE_LOOP_NEW_SYNC

_CATCH_HOOK_ITEM = {'file': 'src/model_center/external/whisper/batch/main.cpp', 'id': 'cue-cpp-std-catch', 'kind': 'replace', 'old': '    } catch(const Failure & e) { std::fprintf(stderr,"%s\\n",e.what()); }\n      catch(...) { std::fputs("batch_failed\\n",stderr); }', 'new': '    } catch(const Failure & e) { std::fprintf(stderr,"%s\\n",e.what()); }\n      catch(const std::exception & e) { std::fprintf(stderr,"batch_std_exception:%s\\n",e.what()); }\n      catch(...) { std::fputs("batch_failed\\n",stderr); }', 'route': 'core'}
if not any(h.get('id') == 'cue-cpp-std-catch' for h in HOOKS):
    HOOKS.append(_CATCH_HOOK_ITEM)


# VAD sentence mode: VAD=true & CueMode=true -> -ml 0 with native whisper.cpp p.vad sentence decoding.
HOOKS[:] = [h for h in HOOKS if h.get("id") != "core-jobopt-cuemode-validate"]

_VAD_SENTENCE_UPDATES = {
    "core-transcribe-cuemode-validate": {
        "new": 'return b.Transcribe != nil && (!b.Transcribe.CueMode || (!b.Transcribe.Stream && b.Component.ID == "whisper-batch")) '
               '&& (b.Transcribe.Options == nil || b.Transcribe.Stream && b.Transcribe.Options.Validate() == nil) && b.Transcribe.EpisodeNumber > 0 && '
               'opaque(b.Transcribe.AssetID) && b.Transcribe.OffsetMS >= 0 && b.Transcribe.OffsetMS <= 86400000 && ((b.Transcribe.Stream && b.Component.ID == "whisper-stream") '
               '|| (!b.Transcribe.Stream && b.Component.ID == "whisper-batch"))',
    },
    "core-int-transcribe-cuemode-validate": {
        "new": 'return v != nil && (!v.CueMode || (!v.Stream && b.Component.ID == "whisper-batch")) && (v.Options == nil || v.Stream && '
               'v.Options.Validate() == nil) && opaqueRuntimeID(v.AssetID) && v.EpisodeNumber > 0 && v.OffsetMS >= 0 && v.OffsetMS <= 86400000 && '
               '(v.Stream && b.Component.ID == "whisper-stream" || !v.Stream && b.Component.ID == "whisper-batch")',
    },
    "core-mc-transcribe-cuemode-validate": {
        "new": 'return v != nil && (!v.CueMode || (!v.Stream && b.Component.ID == "whisper-batch")) && (v.Options == nil || v.Stream && '
               'v.Options.Validate() == nil) && opaqueRuntimeID(v.AssetID) && v.EpisodeNumber > 0 && v.OffsetMS >= 0 && v.OffsetMS <= 86400000 && '
               '(v.Stream && b.Component.ID == "whisper-stream" || !v.Stream && b.Component.ID == "whisper-batch")',
    },
    "core-whisper-exec-cuemode-check": {
        "new": '\tinput := req.Body.Transcribe\n'
               '\tif input != nil && input.CueMode && input.Stream {\n'
               '\t\treturn runtimejobs.Result{}, errors.New("center_request_invalid")\n'
               '\t}\n'
               '\tif input == nil || input.EpisodeNumber < 1 ||',
    },
    "core-shim-whisper-cuemode": {
        "new": '\t\tml := "1"\n'
               '\t\tif req.Options.CueMode && req.Options.VAD {\n'
               '\t\t\tml = "0"\n'
               '\t\t} else if req.Options.CueMode {\n'
               '\t\t\tml = "60"\n'
               '\t\t}\n'
               '\t\targs = append(args, "-ml", ml, "-sow", "-ojf", "-of", filepath.Join(dir, "transcript"), "-np", "-ng")',
    },
    "cue-cpp-batchargs-struct": {
        "new": 'struct BatchArgs { std::string model, wav, output; bool vad; std::string vad_model; int threads; bool cue_mode; bool vad_sentence; int max_len; bool split_on_word; };',
    },
    "cue-cpp-args-pairs": {
        "new": '    for (auto pair : {std::pair<int,const char *>{9,"-ml"},{11,"-sow"},{12,"-ojf"},{13,"-of"},{15,"-np"},{16,"-ng"}}) {\n'
               '        require(std::string(argv[pair.first-shift]) == pair.second, "arguments");\n'
               '    }\n'
               '    const std::string ml_mode(argv[10-shift]);\n'
               '    require(ml_mode == "1" || ml_mode == "60" || ml_mode == "0", "arguments");\n'
               '    const bool cue_mode = ml_mode == "60";\n'
               '    const bool vad_sentence = ml_mode == "0";',
    },
    "cue-cpp-args-return": {
        "new": '    if (cue_mode) require(!vad, "arguments");\n'
               '    if (vad_sentence) require(vad, "arguments");\n'
               '    return {argv[2],argv[4],argv[14-shift],vad,vad ? argv[19-shift] : "",threads,cue_mode,vad_sentence,vad_sentence?0:(cue_mode?60:1),ml_mode=="1"};',
    },
    "cue-cpp-test": {
        "insert": 'const char * cue_args[]={"whisper-batch","-m","model","-f","audio","-l","zh","-ml","60","-sow","-ojf","-of","output","-np","-ng"};\n'
                  '    auto cue_p=batch_args(15,const_cast<char **>(cue_args)); assert(cue_p.cue_mode && !cue_p.vad_sentence && cue_p.max_len==60 && !cue_p.split_on_word);\n'
                  '    assert(parsed.cue_mode==false && !parsed.vad_sentence && parsed.max_len==1 && parsed.split_on_word);\n'
                  '    const char * cue_bad[]={"whisper-batch","-m","model","-f","audio","-l","zh","-ml","30","-sow","-ojf","-of","output","-np","-ng"};\n'
                  '    rejects([&]{batch_args(15,const_cast<char **>(cue_bad));});\n'
                  '    const char * vad_sent_no_vad[]={"whisper-batch","-m","model","-f","audio","-l","zh","-ml","0","-sow","-ojf","-of","output","-np","-ng"};\n'
                  '    rejects([&]{batch_args(15,const_cast<char **>(vad_sent_no_vad));});\n'
                  '    const char * vad_sent_args[]={"whisper-batch","-m","model","-f","audio","-l","zh","-ml","0","-sow","-ojf","-of","output","-np","-ng","--vad","--vad-model","trusted-vad"};\n'
                  '    auto vs_p=batch_args(18,const_cast<char **>(vad_sent_args)); assert(vs_p.vad && vs_p.vad_sentence && !vs_p.cue_mode && vs_p.max_len==0 && !vs_p.split_on_word);\n'
                  '    const char * vad_cue_bad[]={"whisper-batch","-m","model","-f","audio","-l","zh","-ml","60","-sow","-ojf","-of","output","-np","-ng","--vad","--vad-model","trusted-vad"};\n'
                  '    rejects([&]{batch_args(18,const_cast<char **>(vad_cue_bad));});',
    },
}

for _it in HOOKS:
    if _it.get("id") in _VAD_SENTENCE_UPDATES:
        _it.update(_VAD_SENTENCE_UPDATES[_it["id"]])

HOOKS.extend([
    {
        "id": "cue-cpp-vad-skip-external-ranges",
        "file": "src/model_center/external/whisper/batch/main.cpp",
        "kind": "replace",
        "route": "core",
        "old": "        std::vector<VADRange> ranges;\n        if(args.vad) {",
        "new": "        std::vector<VADRange> ranges;\n        if(args.vad && !args.vad_sentence) {",
    },
    {
        "id": "cue-cpp-vad-skip-empty-else-range",
        "file": "src/model_center/external/whisper/batch/main.cpp",
        "kind": "replace",
        "route": "core",
        "old": "        } else ranges.push_back({0,static_cast<int64_t>(audio.size())});",
        "new": "        } else if (!args.vad_sentence) ranges.push_back({0,static_cast<int64_t>(audio.size())});",
    },
    {
        "id": "cue-cpp-vad-sentence-branch",
        "file": "src/model_center/external/whisper/batch/main.cpp",
        "kind": "replace",
        "route": "core",
        "old": '        J doc={{"transcription",J::array()}}; double candidate_end=0; size_t budget=32;\n        for(auto range:ranges) {',
        "new": (
            "        J doc={{\"transcription\",J::array()}}; double candidate_end=0; size_t budget=32;\n"
            "        if(args.vad_sentence) {\n"
            "            auto vp=whisper_vad_default_context_params(); vp.use_gpu=false; vp.n_threads=args.threads;\n"
            "            std::unique_ptr<whisper_vad_context,decltype(&whisper_vad_free)> svad(whisper_vad_init_from_file_with_params(args.vad_model.c_str(),vp),whisper_vad_free);\n"
            "            require(svad!=nullptr,\"vad_model_load\");\n"
            "            auto vpar=whisper_vad_default_params();\n"
            "            vpar.threshold=0.35f;\n"
            "            vpar.min_speech_duration_ms=120;\n"
            "            vpar.min_silence_duration_ms=200;\n"
            "            vpar.max_speech_duration_s=30.0f;\n"
            "            vpar.speech_pad_ms=0;\n"
            "            vpar.samples_overlap=0.0f;\n"
            "            std::unique_ptr<whisper_vad_segments,decltype(&whisper_vad_free_segments)> vsegs(\n"
            "                whisper_vad_segments_from_samples(svad.get(),vpar,audio.data(),static_cast<int>(audio.size())),whisper_vad_free_segments);\n"
            "            require(vsegs!=nullptr,\"vad_failed\");\n"
            "            std::vector<VADRange> vrs; int64_t vend=0;\n"
            "            for(int i=0;i<whisper_vad_segments_n_segments(vsegs.get());++i) {\n"
            "                auto r=vad_range(whisper_vad_segments_get_segment_t0(vsegs.get(),i),whisper_vad_segments_get_segment_t1(vsegs.get(),i),static_cast<int64_t>(audio.size()),vend);\n"
            "                if(r.end>r.start) { vrs.push_back(r); vend=r.end; }\n"
            "            }\n"
            "            std::vector<VADRange> chunks;\n"
            "            for(const auto & r : vrs) {\n"
            "                if(!chunks.empty() && (r.start-chunks.back().end) < 900LL*rate/1000 && (r.end-chunks.back().start) <= 20LL*rate) {\n"
            "                    chunks.back().end=r.end;\n"
            "                } else chunks.push_back(r);\n"
            "            }\n"
            "            std::vector<VADRange> pchunks;\n"
            "            for(size_t i=0;i<chunks.size();++i) {\n"
            "                int64_t s=chunks[i].start, e=chunks[i].end;\n"
            "                int64_t left_lim=i==0 ? 0 : chunks[i-1].end;\n"
            "                int64_t right_lim=i+1==chunks.size() ? static_cast<int64_t>(audio.size()) : chunks[i+1].start;\n"
            "                int64_t pad_s=std::min(static_cast<int64_t>(120*rate/1000),(s-left_lim)/2);\n"
            "                int64_t pad_e=std::min(static_cast<int64_t>(120*rate/1000),(right_lim-e)/2);\n"
            "                pchunks.push_back({s-pad_s,e+pad_e});\n"
            "            }\n"
            "            p.vad=false; p.no_context=true; p.max_len=0; p.split_on_word=false; p.token_timestamps=false;\n"
            "            struct CoarseSeg { std::string text; int64_t wf, wt; };\n"
            "            int64_t prev_to_ms=0, dur_ms=(int64_t)(audio.size()*1000/rate);\n"
            "            for(const auto & c : pchunks) {\n"
            "                if(c.end<=c.start) continue;\n"
            "                int vrc=whisper_full(ctx.get(),p,audio.data()+c.start,static_cast<int>(c.end-c.start));\n"
            "                require(vrc==0,\"decode_failed\");\n"
            "                int vcount=whisper_full_n_segments(ctx.get());\n"
            "                std::vector<CoarseSeg> cs;\n"
            "                for(int s=0;s<vcount;++s) {\n"
            "                    std::string text=whisper_full_get_segment_text(ctx.get(),s);\n"
            "                    auto trim=compact(text);\n"
            "                    if(trim.empty() || (trim.rfind(\"<|\",0)==0 && trim.size()>=4 && trim.substr(trim.size()-2)==\"|>\") || (trim.rfind(\"[_\",0)==0 && (int)trim.back()==93)) continue;\n"
            "                    int64_t wf=std::max(c.start,std::min(c.end,c.start+static_cast<int64_t>(whisper_full_get_segment_t0(ctx.get(),s))*rate/100));\n"
            "                    int64_t wt=std::max(c.start,std::min(c.end,c.start+static_cast<int64_t>(whisper_full_get_segment_t1(ctx.get(),s))*rate/100));\n"
            "                    if(wt<wf) wt=wf;\n"
            "                    cs.push_back({text,wf,wt});\n"
            "                }\n"
            "                int64_t prev_e=c.start;\n"
            "                const size_t K=cs.size();\n"
            "                for(size_t k=0;k<K;++k) {\n"
            "                    int64_t wf=std::max(prev_e,cs[k].wf), wt=std::max(wf,cs[k].wt);\n"
            "                    int vf=-1, vl=-1;\n"
            "                    for(int j=0;j<static_cast<int>(vrs.size());++j) {\n"
            "                        if(vrs[j].end<=wf) continue;\n"
            "                        if(vrs[j].start>=wt && vl>=0) break;\n"
            "                        if(vrs[j].end>wf && vrs[j].start<wt) { if(vf<0) vf=j; vl=j; }\n"
            "                    }\n"
            "                    int64_t f=cs[k].wf, e=cs[k].wt;\n"
            "                    if(vf>=0) {\n"
            "                        f=vrs[vf].start;\n"
            "                        e=vrs[vl].end;\n"
            "                        if(k+1<K) {\n"
            "                            int64_t nwf=cs[k+1].wf, nwt=std::max(nwf,cs[k+1].wt);\n"
            "                            if(nwf<vrs[vl].end && nwt>vrs[vl].start) {\n"
            "                                int64_t mid=std::max(wf,std::min(vrs[vl].end-rate*20/1000,nwf));\n"
            "                                if(mid>f+rate*40/1000) e=std::min(e,mid);\n"
            "                            }\n"
            "                        }\n"
            "                    }\n"
            "                    f=std::max(f,prev_e);\n"
            "                    e=std::max(e,f+rate/100);\n"
            "                    prev_e=e;\n"
            "                    int64_t f0=std::max(prev_to_ms,static_cast<int64_t>(f*1000/rate));\n"
            "                    int64_t t1=std::min(static_cast<int64_t>(e*1000/rate),dur_ms);\n"
            "                    if(t1-f0<120) continue;\n"
            "                    prev_to_ms=t1;\n"
            "                    budget+=cs[k].text.size()+160;\n"
            "                    require(budget<=batch_limit/2,\"output_limit\");\n"
            "                    J one_tok=J::array({{{\"text\",cs[k].text},{\"offsets\",{{\"from\",f0},{\"to\",t1}}}}});\n"
            "                    doc[\"transcription\"].push_back({{\"text\",cs[k].text},{\"offsets\",{{\"from\",f0},{\"to\",t1}}},{\"tokens\",one_tok}});\n"
            "                }\n"
            "            }\n"
            "            batch_write(args.output+\".json\",batch_json(doc)); return 0;\n"
            "        }\n"
            "        for(auto range:ranges) {"
        ),
    },
])

# Core shim hooks: CPU llama thread budget + GPU-ignored relaunch + dialect rewrite slot-0 prefix reuse.
HOOKS.extend([{'kind': 'insert_before',
  'route': 'core',
  'file': 'src/model_center/internal/shim/llama.go',
  'id': 'dialect-llama-cpu-tap-helpers',
  'anchor': 'var errLlamaPort = errors.New("shim: no llama port")',
  'insert': 'const dialectLlamaCPUPreferredThreads = 16\n'
            '\n'
            'type dialectLlamaStderrTap struct {\n'
            '\tmu         sync.Mutex\n'
            '\tbuf        []byte\n'
            '\tgpuIgnored bool\n'
            '}\n'
            '\n'
            'func (t *dialectLlamaStderrTap) Write(p []byte) (int, error) {\n'
            '\tt.mu.Lock()\n'
            '\tdefer t.mu.Unlock()\n'
            '\tt.buf = append(t.buf, p...)\n'
            '\tif len(t.buf) > 16384 {\n'
            '\t\tt.buf = append([]byte(nil), t.buf[len(t.buf)-8192:]...)\n'
            '\t}\n'
            '\tif bytes.Contains(t.buf, []byte("--gpu-layers option will be ignored")) || bytes.Contains(t.buf, '
            '[]byte("compiled without GPU support")) {\n'
            '\t\tt.gpuIgnored = true\n'
            '\t}\n'
            '\treturn len(p), nil\n'
            '}\n'
            '\n'
            'func (t *dialectLlamaStderrTap) ignored() bool {\n'
            '\tt.mu.Lock()\n'
            '\tdefer t.mu.Unlock()\n'
            '\treturn t.gpuIgnored\n'
            '}\n'
            '\n'
            'var dialectLlamaTaps sync.Map\n'
            '\n'
            'func dialectLlamaGPUOffloadIgnored(s *Server) bool {\n'
            '\tif v, ok := dialectLlamaTaps.Load(s); ok {\n'
            '\t\tif tap, ok := v.(*dialectLlamaStderrTap); ok {\n'
            '\t\t\treturn tap.ignored()\n'
            '\t\t}\n'
            '\t}\n'
            '\treturn false\n'
            '}\n'
            '\n'
            'func launchLlamaThreadCount(gpuLayers int) int {\n'
            '\tif gpuLayers > 0 {\n'
            '\t\treturn llamaThreads(true)\n'
            '\t}\n'
            '\tif dialectLlamaCPUPreferredThreads > 0 {\n'
            '\t\treturn dialectLlamaCPUPreferredThreads\n'
            '\t}\n'
            '\treturn cpucount.Physical()\n'
            '}'},
 {'kind': 'insert_after',
  'route': 'core',
  'file': 'src/model_center/internal/shim/llama.go',
  'id': 'dialect-llama-cpu-tap-create',
  'anchor': '\tlogWriter := newLlamaLogWriter(s.cfg.WorkRoot)',
  'insert': '\tdialectTap := &dialectLlamaStderrTap{}\n\tdialectLlamaTaps.Store(s, dialectTap)'},
 {'kind': 'replace',
  'route': 'core',
  'file': 'src/model_center/internal/shim/llama.go',
  'id': 'dialect-llama-cpu-tap-stderr-copy',
  'old': '\t\t_, _ = io.Copy(logWriter, child.Stderr())',
  'new': '\t\t_, _ = io.Copy(io.MultiWriter(logWriter, dialectTap), child.Stderr())'},
 {'kind': 'replace',
  'route': 'core',
  'file': 'src/model_center/internal/shim/llama.go',
  'id': 'dialect-llama-cpu-threads-arg',
  'old': '\t\t"--threads", strconv.Itoa(llamaThreads(gpuLayers > 0)), "--no-mmproj-offload", "--model", req.Model,',
  'new': '\t\t"--threads", strconv.Itoa(launchLlamaThreadCount(gpuLayers)), "--no-mmproj-offload", "--model", '
         'req.Model,'},
 {'kind': 'insert_after',
  'route': 'core',
  'file': 'src/model_center/internal/shim/llama.go',
  'id': 'dialect-llama-cpu-relaunch',
  'anchor': '\tif err != nil && !errors.Is(err, errLlamaPort) {\n'
            '\t\t// Full GPU offload did not become healthy; retry once entirely on CPU.\n'
            '\t\tchild, cancel, base, err = s.launchLlama(req, 0)\n'
            '\t}',
  'insert': '\tif err == nil && dialectLlamaGPUOffloadIgnored(s) {\n'
            '\t\t// CPU-only llama-server ignored --n-gpu-layers 999 and started with 4 GPU-budget threads.\n'
            '\t\t// Relaunch with explicit CPU offload (0) and the measured optimal CPU thread budget.\n'
            '\t\tcancel()\n'
            '\t\t_ = child.Close()\n'
            '\t\tif s.llamaLogDone != nil {\n'
            '\t\t\t<-s.llamaLogDone\n'
            '\t\t\ts.llamaLogDone = nil\n'
            '\t\t}\n'
            '\t\tdialectLlamaTaps.Delete(s)\n'
            '\t\tchild, cancel, base, err = s.launchLlama(req, 0)\n'
            '\t}'},
 {'kind': 'insert_after',
  'route': 'core',
  'file': 'src/model_center/internal/shim/llama.go',
  'id': 'dialect-llama-tap-cleanup-on-close',
  'anchor': '\ts.llamaBase, s.llamaStarted = "", false',
  'insert': '\tdialectLlamaTaps.Delete(s)'},
 {'kind': 'insert_after',
  'route': 'core',
  'file': 'src/model_center/internal/shim/llama.go',
  'id': 'dialect-llama-rewrite-slot0',
  'anchor': '\tbody, err := io.ReadAll(http.MaxBytesReader(w, r.Body, llamaMaxRequest))\n'
            '\tif err != nil {\n'
            '\t\twriteError(w, http.StatusRequestEntityTooLarge, componentprotocol.Fail("component_too_large"))\n'
            '\t\treturn\n'
            '\t}',
  'insert': '\tif bytes.Contains(body, []byte("dialect_rewrite/v1")) {\n'
            '\t\tvar payload map[string]json.RawMessage\n'
            '\t\tif jsonErr := json.Unmarshal(body, &payload); jsonErr == nil && payload != nil {\n'
            '\t\t\tpayload["id_slot"] = json.RawMessage("0")\n'
            '\t\t\tif patched, marshalErr := json.Marshal(payload); marshalErr == nil && len(patched) <= '
            'llamaMaxRequest {\n'
            '\t\t\t\tbody = patched\n'
            '\t\t\t}\n'
            '\t\t}\n'
            '\t}'}])

def adapt_item(item: dict, text: str) -> dict:
    nl = "\r\n" if "\r\n" in text else "\n"
    if nl == "\n":
        return item
    out = dict(item)
    for k in ("old", "new", "anchor", "insert"):
        if k in out and isinstance(out[k], str):
            out[k] = out[k].replace("\n", "\r\n")
    return out



def apply_hook_to_text(text: str, item: dict) -> str:
    item = adapt_item(item, text)
    start_m = f"// dialect-hook:{item['id']}"
    end_m = f"// dialect-hook:end:{item['id']}"
    if item["kind"] in ("insert_before", "insert_after"):
        if start_m in text:
            return text
        if text.count(item["anchor"]) != 1:
            raise RuntimeError(f"anchor count={text.count(item['anchor'])} (expected 1) for {item['id']} in {item['file']}\nANCHOR:\n{item['anchor']}")
        block = start_m + "\n" + item["insert"].strip("\n") + "\n" + end_m
        if item["kind"] == "insert_before":
            return text.replace(item["anchor"], block + "\n" + item["anchor"], 1)
        return text.replace(item["anchor"], item["anchor"] + "\n" + block, 1)
    elif item["kind"] == "replace":
        if item["new"] in text:
            return text
        if text.count(item["old"]) != 1:
            raise RuntimeError(f"replace old count={text.count(item['old'])} (expected 1) for {item['id']} in {item['file']}\nOLD:\n{item['old']}")
        return text.replace(item["old"], item["new"], 1)
    raise RuntimeError(f"unknown kind {item['kind']}")


def remove_hook_from_text(text: str, item: dict) -> str:
    item = adapt_item(item, text)
    start_m = f"// dialect-hook:{item['id']}"
    end_m = f"// dialect-hook:end:{item['id']}"
    if item["kind"] in ("insert_before", "insert_after"):
        lines = text.split("\n")
        starts = [i for i, ln in enumerate(lines) if ln.strip() == start_m]
        ends = [i for i, ln in enumerate(lines) if ln.strip() == end_m]
        if not starts and not ends:
            return text
        if len(starts) != 1 or len(ends) != 1 or ends[0] < starts[0]:
            raise RuntimeError(f"marker pair broken for {item['id']} in {item['file']}")
        del lines[starts[0]:ends[0] + 1]
        return "\n".join(lines)
    elif item["kind"] == "replace":
        if item["new"] not in text:
            return text
        if text.count(item["new"]) != 1:
            raise RuntimeError(f"replace new count != 1 during removal for {item['id']} in {item['file']}")
        return text.replace(item["new"], item["old"], 1)
    raise RuntimeError(f"unknown kind {item['kind']}")


CRLF = chr(13) + chr(10)
LF = chr(10)


def preserve_eol(orig_text: str, formatted_lf: str) -> str:
    if CRLF in orig_text:
        return formatted_lf.replace(LF, CRLF)
    return formatted_lf


def apply_hooks() -> None:
    contents: dict[str, str] = {}
    touched_order: list[str] = []
    for item in HOOKS:
        rel = item["file"]
        if rel not in contents:
            contents[rel] = read_text(REPO / rel)
            touched_order.append(rel)
        contents[rel] = apply_hook_to_text(contents[rel], item)
    formatted = {rel: (preserve_eol(text, gofmt_text(text)) if rel.endswith(".go") else text) for rel, text in contents.items()}
    for rel in touched_order:
        if read_text(REPO / rel) != formatted[rel]:
            write_text(REPO / rel, formatted[rel])
            print(f"patched {rel}")


SHARE_FIELDS = ("uses_models", "uses_model_dirs", "uses_component_dirs", "uses_venvs")


def route_entry(key: str, meta: dict) -> dict:
    entry = dict(meta)
    deps = list(entry.get("code_deps") or [])
    bad_self = key in deps
    unknown = sorted(set(deps) - set(ROUTES.keys()))
    if bad_self or unknown:
        raise RuntimeError(f"route {key} invalid code_deps (self={bad_self}, unknown={unknown})")
    entry["code_deps"] = sorted(set(deps))
    for f in SHARE_FIELDS:
        entry[f] = sorted(set(entry.get(f) or []))
    entry["hooks"] = [item for item in HOOKS if item["route"] == key]
    return entry


def compute_removal_plan(ledger: dict, raw: str, cascade_dependents: bool):
    """Returns (selected_set, remove_core, cascade_added_set, blocked_dict). Pure, touches no files."""
    active_keys = set((ledger.get("routes") or {}).keys())
    if raw.strip().lower() == "all":
        selected = set(active_keys)
        return selected, True, set(), {}
    selected = {x.strip() for x in raw.split(",") if x.strip()}

    def code_deps_of(rk: str) -> set[str]:
        ent = (ledger.get("routes") or {}).get(rk) or {}
        if "code_deps" in ent:
            return set(ent.get("code_deps") or [])
        return set((ROUTES.get(rk) or {}).get("code_deps") or [])

    cascade_added: set[str] = set()
    while True:
        surviving = active_keys - selected
        blocked: dict[str, list[str]] = {}
        for sk in sorted(surviving):
            hit = sorted(code_deps_of(sk) & selected)
            if hit:
                blocked[sk] = hit
        if not blocked:
            break
        if not cascade_dependents:
            return selected, False, set(), blocked
        for sk in blocked:
            if sk not in selected:
                selected.add(sk)
                cascade_added.add(sk)
    remove_core = bool(active_keys) and len(active_keys - selected) == 0
    return selected, remove_core, cascade_added, {}


def validate_routes_table() -> None:
    seen_files = set(CORE_NEW_FILES)
    seen_models: set[str] = set()
    seen_scenes: set[str] = set()
    seen_components: set[str] = set()
    for key, meta in ROUTES.items():
        entry = route_entry(key, meta)
        for f in entry["new_files"]:
            if f in seen_files:
                raise RuntimeError(f"duplicate new_files ownership for {f} at route {key}")
            seen_files.add(f)
        for m in entry["models"]:
            if m in seen_models:
                raise RuntimeError(f"duplicate owned model {m} at route {key}")
            seen_models.add(m)
        for sc in entry.get("scenes") or []:
            if sc in seen_scenes:
                raise RuntimeError(f"duplicate owned scene {sc} at route {key}")
            seen_scenes.add(sc)
        for cp in entry.get("components") or []:
            if cp in seen_components:
                raise RuntimeError(f"duplicate owned component {cp} at route {key}")
            seen_components.add(cp)
        own_m = set(entry["models"])
        if own_m & set(entry["uses_models"]):
            raise RuntimeError(f"route {key} lists same model in both models and uses_models")


EXTERNAL_AUDIT_NAME = "dialect_experiment_ledger.json"


def external_dialect_root() -> Path:
    return REPO / MC / "external" / "dialect"


def cleanup_external_empty_dirs() -> None:
    ext_root = external_dialect_root()
    if not ext_root.is_dir():
        return
    subs = [p for p in ext_root.rglob("*") if p.is_dir() and not p.is_symlink()]
    for d in sorted(subs, key=lambda p: len(p.parts), reverse=True):
        try:
            d.rmdir()
        except OSError:
            pass


def remove_external_code_keep_audit() -> None:
    """After full removal, wipe every code/script/cache entry under external/dialect, keeping only audit JSON."""
    ext_root = external_dialect_root()
    if not ext_root.is_dir():
        return
    for child in list(ext_root.iterdir()):
        if child.name == EXTERNAL_AUDIT_NAME and child.is_file() and not child.is_symlink():
            continue
        if child.is_symlink():
            continue
        if child.is_dir():
            shutil.rmtree(child, ignore_errors=True)
        elif child.is_file():
            try:
                child.unlink()
            except OSError as exc:
                raise RuntimeError(f"failed to delete external dialect file {child}: {exc}")


def load_ledger() -> dict:
    if LEDGER_PATH.is_file():
        return json.loads(LEDGER_PATH.read_text(encoding="utf-8"))
    return {"schema": 1, "created_at": dt.datetime.now(dt.timezone.utc).isoformat(), "routes": {}, "core": {}, "removed_routes": []}


def save_ledger(data: dict) -> None:
    LEDGER_PATH.write_text(json.dumps(data, ensure_ascii=False, indent=2) + "\n", encoding="utf-8", newline="\n")


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("command", choices=["apply", "remove", "status"])
    ap.add_argument("--routes", default="")
    ap.add_argument("--reason", default="方案被淘汰，从模型中心移除")
    ap.add_argument("--cascade-dependents", action="store_true",
                    help="also remove active routes whose code_deps depend on selected routes (default: refuse)")
    args = ap.parse_args()

    if args.command == "status":
        ledger = load_ledger()
        print(json.dumps({"active_routes": sorted(ledger.get("routes", {}).keys()),
                          "removed_routes": [x["route"] for x in ledger.get("removed_routes", [])]}, ensure_ascii=False))
        return

    ledger = load_ledger()
    if args.command == "apply":
        validate_routes_table()
        apply_hooks()
        ledger["core"] = {
            "models": [],
            "components": [],
            "scenes": [],
            "new_files": CORE_NEW_FILES,
            "hooks": [item for item in HOOKS if item["route"] == "core"],
            "note": "方言实验共享内核（shim 代理、契约校验映射、Go 监督器源码）；最后一条方言路线移除时自动一并删除。",
        }
        for key, meta in ROUTES.items():
            ledger["routes"][key] = route_entry(key, meta)
        save_ledger(ledger)
        print(f"ledger written: {LEDGER_PATH}")
        return

    raw = args.routes.strip().lower()
    if not raw:
        raise SystemExit("--routes is required for remove (route keys or all)")
    unknown = set() if raw == "all" else ({x.strip() for x in raw.split(",") if x.strip()} - set(ROUTES.keys()))
    if unknown:
        raise SystemExit(f"unknown routes: {sorted(unknown)}")
    selected, remove_core, cascade_added, blocked = compute_removal_plan(ledger, raw, args.cascade_dependents)
    if blocked:
        details = "; ".join(f"{k} depends on {v}" for k, v in blocked.items())
        raise SystemExit(
            f"refusing removal: surviving routes still depend on selected routes via code_deps: {details}. "
            f"Remove dependents together in --routes, pass --cascade-dependents to remove them too, or remove dependents first."
        )
    if cascade_added:
        print(f"cascade removing dependent routes: {sorted(cascade_added)}")
    active_keys = set((ledger.get("routes") or {}).keys())
    selected = {rk for rk in selected if rk in active_keys}

    revert_routes_set = set(selected) | ({"core"} if remove_core else set())
    contents: dict[str, str] = {}
    for item in reversed([x for x in HOOKS if x["route"] in revert_routes_set]):
        rel = item["file"]
        if rel not in contents:
            contents[rel] = read_text(REPO / rel)
        contents[rel] = remove_hook_from_text(contents[rel], item)
    formatted = {rel: (preserve_eol(text, gofmt_text(text)) if rel.endswith(".go") else text) for rel, text in contents.items()}

    for rel in sorted(contents):
        if read_text(REPO / rel) != formatted[rel]:
            write_text(REPO / rel, formatted[rel])
            print(f"reverted {rel}")

    for key in sorted(selected):
        meta = ROUTES[key]
        for rel in meta["new_files"]:
            p = REPO / rel
            if p.is_file():
                p.unlink()
                if p.suffix == ".py" and (p.parent / "__pycache__").is_dir():
                    shutil.rmtree(p.parent / "__pycache__", ignore_errors=True)
                print(f"deleted {rel}")
        ledger.get("routes", {}).pop(key, None)
        ledger.setdefault("removed_routes", []).append({
            "route": key,
            "removed_at": dt.datetime.now(dt.timezone.utc).isoformat(),
            "reason": args.reason,
            "removed_model_ids": meta["models"],
            "removed_component_ids": meta["components"],
            "removed_scene_ids": meta["scenes"],
            "cascade_dependent": key in cascade_added,
        })
        print(f"route {key} removed: models={meta['models']} components={meta['components']} scenes={meta['scenes']}")

    # Clean up empty dialect-specific parent dirs left behind by deleted files.
    for cand in ("src/engine/internal/dialect", "src/engine/cmd/dialect-cli", f"{MC}/cmd/dialect-runtime"):
        d = REPO / cand
        if d.is_dir() and not any(d.iterdir()):
            d.rmdir()
    cleanup_external_empty_dirs()

    if remove_core:
        for rel in CORE_NEW_FILES:
            p = REPO / rel
            if p.is_file():
                p.unlink()
                if p.suffix == ".py" and (p.parent / "__pycache__").is_dir():
                    shutil.rmtree(p.parent / "__pycache__", ignore_errors=True)
                print(f"deleted {rel}")
        docs_dir = REPO / MC / "docs" / "dialect"
        if docs_dir.is_dir():
            shutil.rmtree(docs_dir, ignore_errors=True)
            print("deleted src/model_center/docs/dialect docs directory")
        ledger["core_removed_at"] = dt.datetime.now(dt.timezone.utc).isoformat()
        ledger["core"] = {}
        print("core dialect hooks and files removed")
    for cand in ("src/engine/internal/dialect", "src/engine/cmd/dialect-cli", f"{MC}/cmd/dialect-runtime"):
        d = REPO / cand
        if d.is_dir() and not any(d.iterdir()):
            d.rmdir()
    save_ledger(ledger)
    if remove_core:
        remove_external_code_keep_audit()
        print(f"external/dialect code removed; audit kept at {external_dialect_root() / EXTERNAL_AUDIT_NAME}")


if __name__ == "__main__":
    main()
