package devapp

// 中心高光链镜像守护(Req 8.2):devapp 与 userapp 的中心链文件必须逐字同构,
// 只有登记在册的本地化接缝允许分叉。归一规则＝CRLF→LF + internal/dev/→internal/user/
// + package devapp→package userapp;import 块与文件头注释单独比对,不参与声明比对。
//
// 具名例外分四类,新增分叉必须先改本表并写理由,否则守护转红:
//  1. global:类型来源归一(dev 契约类型在 dev/highlight,user 在 user/config);
//  2. decls:授权/配置源/策略源三处本地化接缝,按声明登记替换;
//  3. declInserts:只存在于用户版的整段(开发版无服务器基),按锚点插回后比对;
//  4. devOnly/userOnly:单侧存在的声明与 import(开发版无服务器基,用户版无本地参数库)。
//
// 不跑 dart format;本文件只读源码比字节,不改任何被测文件。

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

type mirrorSeam struct {
	dev, user, reason string
}

// mirrorInsert 登记「只存在于用户版」的段落:开发版没有服务器基,这类段落
// 不是替换而是缺失,按锚点插回后再比对,避免用空串替换造成全文插入。
type mirrorInsert struct {
	anchor, text, reason string
}

type centerMirror struct {
	file            string
	whole           bool
	global          []mirrorSeam
	decls           map[string][]mirrorSeam
	declInserts     map[string][]mirrorInsert
	devOnly         []string
	userOnly        []string
	devOnlyImports  []string
	userOnlyImports []string
}

// 类型来源归一:dev 的 FrozenCenterExecution/Config 契约在 internal/dev/highlight,
// user 的在 internal/user/config。这是既有的 dev/user 配置域划分,不是漂移。
var centerTypeSeams = []mirrorSeam{
	{"localhighlight.FrozenCenterExecution", "config.FrozenCenterExecution", "dev 契约类型源＝dev/highlight,user＝user/config"},
	{"localhighlight.Config{", "config.HighlightExecutionSnapshot{", "同上:执行投影类型名"},
	{"HighlightAnalysisCfg: snapshot.Analysis", "Analysis: snapshot.Analysis", "同上:执行投影字段名(dev 内联聚合,user 命名 analysis 键)"},
	{"localhighlight.LocalConfig{", "config.HighlightLocalCfg{", "同上:本地媒体子配置类型名"},
	{"highlight.FrozenCenterExecution", "config.FrozenCenterExecution", "create 侧未起别名,直接包名引用"},
	{"highlight.Config", "config.HighlightConfig", "create 侧 public 配置类型名"},
	{"highlight.CenterMediaConfig", "config.CenterMediaConfig", "create 侧媒体子配置类型名"},
	{"highlight.CenterExecutionBinding", "config.CenterExecutionBinding", "create 侧绑定类型名"},
}

var centerMirrors = []centerMirror{
	{file: "highlight_center_session.go", whole: true},
	{file: "center_media_journal.go", whole: true},
	{
		file:   "highlight_center_run.go",
		global: centerTypeSeams,
		decls: map[string][]mirrorSeam{
			"server.runCenterHighlightTask": {
				{"// 开发版授权判据在本地:vf.Check 即 localAuthReady(development.key 绑定校验)。\n\tif vf == nil {",
					"if vf == nil || s.guard == nil {",
					"授权段:开发版判据是 localAuthReady(development.key 本机绑定),没有远端 guard"},
				{"&localParamsVerifier{check: vf.Check, core: core, version: version}",
					"&prefetchedVerifier{delegate: vf, core: core, version: version}",
					"配置源:开发版参数取自本机参数库(localParamsVerifier),用户版预取服务端下发(prefetchedVerifier)"},
				{"highlightEpisodes(tk)", "userHighlightEpisodes(tk)", "既有 dev/user 助手函数命名差异(highlight_task.go),非本次引入"},
				{"highlightEpisodesForRun(tk,", "userHighlightEpisodesForRun(tk,", "dev/user 助手函数命名差异,同上"},
			},
		},
		declInserts: map[string][]mirrorInsert{
			"server.runCenterHighlightTask": {{
				anchor: "\tvf = preparedVerifier\n",
				text:   "\ts.applyRuntimeHighlightOverrides(&snapshot, core, cfg, tk.ParamsJSON)\n",
				reason: "配置源:用户版每次运行按 verify-task 全量下发重新叠加本地覆盖层;开发版本地参数库即唯一真值,冻结快照即执行值,无此运行时合并",
			}},
		},
		userOnly:       []string{"server.applyRuntimeHighlightOverrides", "centerTaskPersistsLocalHighlight"},
		devOnlyImports: []string{`localhighlight "fengshen-slicer/engine/internal/user/highlight"`},
	},
	{
		file:   "highlight_center_create.go",
		global: centerTypeSeams,
		decls: map[string][]mirrorSeam{
			"server.readCenterTimbre": {
				{"// readCenterTimbre 与用户版同语义,只是参数来源换成本地参数库(用户版经\n// guard.FetchCore 取服务端下发参数)。读取后立即清零秘方域,绝不落盘。\n", "", "本地化接缝说明注释"},
				{"if err := s.localAuthReady(ctx); err != nil {\n\t\treturn domain.CenterTimbreConfig{}, err\n\t}",
					"if s.guard == nil {\n\t\treturn domain.CenterTimbreConfig{}, errors.New(\"highlight_authorization_required\")\n\t}",
					"授权段:开发版走 localAuthReady,用户版走远端 guard"},
				{"var ti map[string]any\n\tif err := json.Unmarshal(info, &ti); err != nil {\n\t\treturn domain.CenterTimbreConfig{}, err\n\t}\n\tcore, _, err := s.paramsForClient(paramlock.ClientVersionFrom(ti))",
					"core, _, err := s.guard.FetchCore(ctx, info)",
					"配置源:开发版从本机参数库按客户端版本取参数,用户版从服务端 FetchCore"},
				{"defer func() { *core = config.CoreProfile{} }()", "defer cardkey.Zeroize(core)", "秘方域清零:两侧等价实现,开发版直接置零结构体"},
			},
			"server.resolveCenterExportPolicy": {
				{"// resolveCenterExportPolicy 就地签发导出策略:开发版没有远端策略签发方,\n// config.json highlight.export 是唯一策略来源。创建向导读取时自动落版现有配置;\n// 直接创建请求仍不产生配置写副作用。\n", "", "本地化接缝说明注释"},
				{"public, err := s.highlightManager().LoadPublic()\n\tif err != nil {\n\t\treturn highlightapi.ExportPolicyResolveResponse{}, err\n\t}\n\tif public.Version < 1 {\n\t\tif taskID != \"highlight-export-policy-preview\" {\n\t\t\treturn highlightapi.ExportPolicyResolveResponse{}, errors.New(\"highlight_export_policy_missing\")\n\t\t}\n\t\tpublic, _, err = s.highlightManager().Save(ctx, public, \"\")\n\t\tif err != nil {\n\t\t\treturn highlightapi.ExportPolicyResolveResponse{}, err\n\t\t}\n\t}",
					"if s.highlightExportPolicyResolver != nil {\n\t\treturn s.highlightExportPolicyResolver(ctx, taskID, taskInfo)\n\t}",
					"策略源:开发版唯一真值＝本机 config.json highlight.export,向导读取时自动落版现有配置;用户版可注入远端 resolver"},
				{"if public.Export != nil {\n\t\tpolicy = domain.ExportPolicy{Schema: 1, ExportDurationSeconds: public.Export.ExportDurationSeconds}\n\t}\n\t", "", "策略源:开发版从本地导出域取时长上下限,用户版未下发时保留草案默认"},
				{"Version: public.Version", "Version: 1", "策略源:开发版策略版本＝本地配置版本,用户版恒 1"},
			},
			"writeCenterPolicyError": {
				{"// writeCenterPolicyError 本地语境错误映射:本地授权失败→403(文案同用户版\n// 设备授权分支),其余一律 503 highlight_export_policy_missing,不泄露内部细节。\n", "", "本地化接缝说明注释"},
				{"if errors.Is(err, cardkey.ErrLocalAuthNoKey) || errors.Is(err, cardkey.ErrLocalAuthNotActivated) || errors.Is(err, cardkey.ErrLocalAuthDeviceMismatch) {\n\t\tmodelCenterError(w, http.StatusForbidden, \"highlight_authorization_required\", \"高光设备授权失败\")",
					"var coded *cardkey.CodedError\n\tif errors.As(err, &coded) {\n\t\tmodelCenterError(w, http.StatusForbidden, coded.Code, \"高光设备授权失败\")\n\t\treturn\n\t}\n\tvar apiErr *highlightapi.Error\n\tif errors.As(err, &apiErr) && apiErr.Status == http.StatusForbidden {\n\t\tmodelCenterError(w, 403, string(apiErr.Code), \"高光授权失败\")\n\t\treturn\n\t}\n\tif errors.As(err, &apiErr) && apiErr.Status == http.StatusUnauthorized {\n\t\tmodelCenterError(w, 401, string(apiErr.Code), \"高光授权失败\")",
					"授权段:开发版只有三个本地授权哨兵错误,没有远端 CodedError/highlightapi.Error 分支"},
			},
			"freezeCenterHighlight": {
				{"// 与用户版逐字同构;public 源是本机 ConfigManager(配置逻辑=管理版),不含服务器基。\n", "", "本地化接缝说明注释"},
			},
			"server.prepareCenterHighlight": {
				{"// prepareCenterHighlight 与用户版逐字同构,仅两处本地化接缝:\n//  1. 策略来自 resolveCenterExportPolicy(本机 config.json highlight.export);\n//  2. public 直接取 ConfigManager.LoadPublic()——本地配置即唯一真值,没有\n//     「服务器基 + 本地覆盖」双层(用户版 highlightServerBase/applyLocalHighlightOverlay\n//     的服务器基语义在开发版不存在)。\n", "", "本地化接缝说明注释"},
				{"req devTaskCreateRequest", "req taskCreateRequest", "既有 dev/user 创建请求类型命名差异(task_v2.go),非本次引入"},
			},
		},
		declInserts: map[string][]mirrorInsert{
			"server.resolveCenterExportPolicy": {{
				anchor: "\tpolicy := domain.DraftExportPolicy()\n",
				text:   "\t// 与高光配置页同源:服务器 highlight.export 作为 base,本地显式覆盖恒胜。\n\t// 离线或服务器未下发该域时保留原有 3..60 草稿,不改变离线创建语义。\n\tif s.highlightServerReader != nil || s.guard != nil {\n\t\tread := s.highlightServerReader\n\t\tif read == nil {\n\t\t\tread = func(ctx context.Context, info json.RawMessage) (*config.CoreProfile, error) {\n\t\t\t\tcore, _, err := s.guard.FetchCore(ctx, info)\n\t\t\t\treturn core, err\n\t\t\t}\n\t\t}\n\t\tcore, readErr := read(ctx, taskInfo)\n\t\tif core != nil {\n\t\t\tif readErr == nil && core.Highlight.Export != nil {\n\t\t\t\tpolicy.ExportDurationSeconds = core.Highlight.Export.ExportDurationSeconds\n\t\t\t}\n\t\t\tcardkey.Zeroize(core)\n\t\t}\n\t}\n\tif local, err := s.loadConfig(); err == nil && local.HighlightExportOverride != nil {\n\t\tpolicy.ExportDurationSeconds = local.HighlightExportOverride.ExportDurationSeconds\n\t}\n",
				reason: "策略源:用户版服务器导出域为 base,本地 config.json 显式覆盖恒胜;开发版无服务器 base",
			}},
			"server.prepareCenterHighlight": {{
				anchor: "\tpublic, err := s.highlightManager().LoadPublic()\n\tif err != nil {\n\t\twriteHighlightConfigError(w, err)\n\t\treturn nil, false\n\t}\n",
				text:   "\t// 调参与媒体 base 取服务器下发/代码默认,档案只供身份与凭据;再叠 config.json 覆盖。\n\tpublic.HighlightAnalysisCfg, public.Media = s.highlightServerBase(r.Context(), id, info)\n\tpublic = s.applyLocalHighlightOverlay(public)\n",
				reason: "配置源:开发版本地配置即唯一真值,不存在「服务器基+本地覆盖」双层,故该三行整段缺失",
			}},
		},
		devOnly:  []string{"withClientVer"},
		userOnly: []string{"highlightExportPolicyResolver", "taskCreateRequest", "decodeTaskCreate", "server.applyLocalHighlightOverlay"},
		devOnlyImports: []string{
			`"fengshen-slicer/engine/internal/user/highlight"`,
			`"fengshen-slicer/engine/internal/user/paramlock"`,
		},
		userOnlyImports: []string{`"bytes"`, `"io"`},
	},
}

func normalizeMirrorSource(raw []byte) string {
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	text = strings.ReplaceAll(text, "internal/dev/", "internal/user/")
	text = strings.ReplaceAll(text, "package devapp", "package userapp")
	// 文件尾空行属既有基线差异(userapp/highlight_center_session.go 无尾换行),
	// 不是算法漂移;归一后比对,避免为对齐尾换行去改用户版文件。
	return strings.TrimRight(text, "\n")
}

// mirrorDecls 按顶层声明切分 import 块之后的源码,doc 注释归入其声明。
// 返回声明名→原文片段,以及 import 规格集合。
func mirrorDecls(t *testing.T, path, text string) (map[string]string, []string) {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, text, parser.ParseComments)
	if err != nil {
		t.Fatalf("%s 解析失败: %v", path, err)
	}
	var imports []string
	for _, spec := range file.Imports {
		alias := ""
		if spec.Name != nil {
			alias = spec.Name.Name + " "
		}
		imports = append(imports, alias+spec.Path.Value)
	}
	sort.Strings(imports)

	regions := make(map[string]string)
	decls := make([]ast.Decl, 0, len(file.Decls))
	for _, decl := range file.Decls {
		// import 块单独按集合比对,不参与声明比对(两侧分组顺序是既有基线差异)。
		if gen, ok := decl.(*ast.GenDecl); ok && gen.Tok == token.IMPORT {
			continue
		}
		decls = append(decls, decl)
	}
	for i, decl := range decls {
		start := fset.Position(decl.Pos()).Offset
		if doc := docOf(decl); doc != nil {
			start = fset.Position(doc.Pos()).Offset
		}
		end := len(text)
		if i+1 < len(decls) {
			next := decls[i+1]
			end = fset.Position(next.Pos()).Offset
			if doc := docOf(next); doc != nil {
				end = fset.Position(doc.Pos()).Offset
			}
		}
		regions[declName(decl)] = strings.TrimRight(text[start:end], "\n")
	}
	return regions, imports
}

func docOf(decl ast.Decl) *ast.CommentGroup {
	switch d := decl.(type) {
	case *ast.FuncDecl:
		return d.Doc
	case *ast.GenDecl:
		return d.Doc
	}
	return nil
}

func declName(decl ast.Decl) string {
	switch d := decl.(type) {
	case *ast.FuncDecl:
		// 方法带接收者前缀,避免不同接收者的同名方法在表里互相覆盖。
		if d.Recv != nil && len(d.Recv.List) > 0 {
			return receiverName(d.Recv.List[0].Type) + "." + d.Name.Name
		}
		return d.Name.Name
	case *ast.GenDecl:
		for _, spec := range d.Specs {
			switch s := spec.(type) {
			case *ast.TypeSpec:
				return s.Name.Name
			case *ast.ValueSpec:
				if len(s.Names) > 0 {
					return s.Names[0].Name
				}
			}
		}
	}
	return ""
}

func receiverName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.StarExpr:
		return receiverName(e.X)
	case *ast.Ident:
		return e.Name
	case *ast.IndexExpr:
		return receiverName(e.X)
	}
	return "?"
}

func applySeams(text string, seams []mirrorSeam) string {
	for _, seam := range seams {
		text = strings.ReplaceAll(text, seam.dev, seam.user)
	}
	return text
}

// applyInserts 把用户版独有段落按锚点插回开发版文本,使「缺失」而非「替换」
// 的分叉也能逐字比对。锚点必须唯一命中,否则守护转红(例外表失效)。
func applyInserts(t *testing.T, decl, text string, inserts []mirrorInsert) string {
	t.Helper()
	for _, ins := range inserts {
		if strings.Count(text, ins.anchor) != 1 {
			t.Fatalf("声明 %s 的插入锚点命中 %d 次(须恰好 1 次),例外表已失效:%q",
				decl, strings.Count(text, ins.anchor), ins.anchor)
		}
		text = strings.Replace(text, ins.anchor, ins.anchor+ins.text, 1)
	}
	return text
}

func withoutRegistered(all, registered []string) []string {
	var out []string
	for _, item := range all {
		found := false
		for _, skip := range registered {
			if item == skip {
				found = true
				break
			}
		}
		if !found {
			out = append(out, item)
		}
	}
	return out
}

func TestCenterChainMirrorsUserapp(t *testing.T) {
	for _, mirror := range centerMirrors {
		t.Run(mirror.file, func(t *testing.T) {
			devRaw, err := os.ReadFile(mirror.file)
			if err != nil {
				t.Fatal(err)
			}
			userRaw, err := os.ReadFile(filepath.Join("..", "userapp", mirror.file))
			if err != nil {
				t.Fatal(err)
			}
			devText := normalizeMirrorSource(devRaw)
			userText := normalizeMirrorSource(userRaw)
			if mirror.whole {
				if devText != userText {
					t.Fatalf("%s 应整文件逐字同构,出现未登记漂移", mirror.file)
				}
				return
			}

			devImports := mirrorImportSet(t, mirror.file, devText)
			userImports := mirrorImportSet(t, mirror.file, userText)
			devOnly := withoutRegistered(devImports, userImports)
			userOnly := withoutRegistered(userImports, devImports)
			if !equalStrings(withoutRegistered(devOnly, mirror.devOnlyImports), nil) ||
				!equalStrings(withoutRegistered(userOnly, mirror.userOnlyImports), nil) {
				t.Fatalf("%s import 漂移未登记: devOnly=%v userOnly=%v", mirror.file, devOnly, userOnly)
			}

			devDecls, _ := mirrorDecls(t, mirror.file, devText)
			userDecls, _ := mirrorDecls(t, mirror.file, userText)
			for _, name := range mirror.devOnly {
				if _, ok := devDecls[name]; !ok {
					t.Errorf("%s 登记的开发版专属声明 %s 已消失,须更新例外表", mirror.file, name)
				}
				if _, ok := userDecls[name]; ok {
					t.Errorf("%s 开发版专属声明 %s 出现在用户版,例外登记失效", mirror.file, name)
				}
			}
			for _, name := range mirror.userOnly {
				if _, ok := userDecls[name]; !ok {
					t.Errorf("%s 登记的用户版专属声明 %s 已消失,须更新例外表", mirror.file, name)
				}
				if _, ok := devDecls[name]; ok {
					t.Errorf("%s 用户版专属声明 %s 出现在开发版,例外登记失效", mirror.file, name)
				}
			}

			names := make([]string, 0, len(devDecls)+len(userDecls))
			seen := map[string]bool{}
			for name := range devDecls {
				if !seen[name] {
					seen[name] = true
					names = append(names, name)
				}
			}
			for name := range userDecls {
				if !seen[name] {
					seen[name] = true
					names = append(names, name)
				}
			}
			sort.Strings(names)
			for _, name := range names {
				if contains(mirror.devOnly, name) || contains(mirror.userOnly, name) {
					continue
				}
				devBody, devOK := devDecls[name]
				userBody, userOK := userDecls[name]
				if !devOK || !userOK {
					t.Errorf("%s 声明 %s 单侧缺失(dev=%v user=%v),须登记为 devOnly/userOnly 或补齐",
						mirror.file, name, devOK, userOK)
					continue
				}
				seams := append(append([]mirrorSeam{}, mirror.global...), mirror.decls[name]...)
				got := applyInserts(t, name, applySeams(devBody, seams), mirror.declInserts[name])
				if got != userBody {
					t.Errorf("%s 声明 %s 出现未登记漂移(已应用 %d 条替换例外 + %d 条插入例外):\n--- dev(归一后) ---\n%s\n--- user ---\n%s",
						mirror.file, name, len(seams), len(mirror.declInserts[name]), got, userBody)
				}
			}
		})
	}
}

func mirrorImportSet(t *testing.T, path, text string) []string {
	t.Helper()
	_, imports := mirrorDecls(t, path, text)
	return imports
}

func contains(list []string, item string) bool {
	for _, candidate := range list {
		if candidate == item {
			return true
		}
	}
	return false
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
