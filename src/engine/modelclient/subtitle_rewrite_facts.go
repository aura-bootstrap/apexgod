package modelclient

import (
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	subtitleArabicNumberPattern  = regexp.MustCompile(`[+-]?(?:[0-9０-９]+(?:,[0-9０-９]{3})*(?:\.[0-9０-９]+)?)(?:%|％)?`)
	subtitleChineseNumberPattern = regexp.MustCompile(`(?:第)?[零〇一二两三四五六七八九十百千万亿兆]+(?:点[零〇一二两三四五六七八九]+)?(?:%|％|个|只|条|次|年|月|日|号|天|小时|分钟|秒|岁|元|块|米|公里|层|集|部|位|名|倍|人|本|张|首|段|种|项|封|件|台|辆|场|期|周|星期)?`)
	subtitleLatinProperPattern   = regexp.MustCompile(`[A-Za-z]+(?:[._·-][A-Za-z]+)*`)
	subtitleBookTitlePattern     = regexp.MustCompile(`《([^》]+)》`)
	subtitleMentionPattern       = regexp.MustCompile(`[@#][\p{L}\p{N}._-]+`)
	subtitleOrganizationPattern  = regexp.MustCompile(`[\p{Han}·]{2,}(?:公司|集团|大学|学院|医院|银行|电视台|工作室)`)
	subtitleChineseNamePattern   = regexp.MustCompile(`(?:^|[\s，。！？、；：“”"'（）()《》]|和|与|跟|叫|是|向|被|由)((?:欧阳|司马|诸葛|上官|慕容|皇甫|尉迟|公孙|司徒|独孤|南宫|西门|东方|令狐|宇文|长孙|赵|钱|孙|李|周|吴|郑|王|冯|陈|褚|卫|蒋|沈|韩|杨|朱|秦|尤|许|何|吕|施|张|孔|曹|严|华|金|魏|陶|姜|戚|谢|邹|喻|柏|水|窦|章|云|苏|潘|葛|奚|范|彭|郎|鲁|韦|昌|马|苗|凤|花|方|俞|任|袁|柳|鲍|史|唐|费|廉|岑|薛|雷|贺|倪|汤|滕|殷|罗|毕|郝|邬|安|常|乐|于|时|傅|皮|卞|齐|康|伍|余|元|卜|顾|孟|平|黄|和|穆|萧|尹|姚|邵|湛|汪|祁|毛|禹|狄|米|贝|明|臧|计|伏|成|戴|谈|宋|茅|庞|熊|纪|舒|屈|项|祝|董|梁|杜|阮|蓝|闵|席|季|麻|强|贾|路|娄|危|江|童|颜|郭|梅|盛|林|刁|钟|徐|邱|骆|高|夏|蔡|田|樊|胡|凌|霍|虞|万|支|柯|管|卢|莫|经|房|裘|缪|干|解|应|宗|丁|宣|邓|郁|单|杭|洪|包|诸|左|石|崔|吉|钮|龚|程|嵇|邢|滑|裴|陆|荣|翁|荀|羊|惠|甄|曲|封|芮|羿|储|靳|汲|邴|糜|松|井|段|富|巫|乌|焦|巴|弓|牧|隗|山|谷|车|侯|宓|蓬|全|郗|班|仰|秋|仲|伊|宫|宁|仇|栾|暴|甘|厉|戎|祖|武|符|刘|景|詹|束|龙|叶|幸|司|韶|郜|黎|蓟|薄|印|宿|白|怀|蒲|邰|从|鄂|索|咸|籍|赖|卓|蔺|屠|蒙|池|乔|阴|胥|能|苍|双|闻|莘|党|翟|谭|贡|劳|逄|姬|申|扶|堵|冉|宰|郦|雍|桑|桂|濮|牛|寿|通|边|扈|燕|冀|浦|尚|农|温|别|庄|晏|柴|瞿|阎|充|慕|连|茹|习|宦|艾|鱼|容|向|古|易|慎|戈|廖|庾|终|暨|居|衡|步|都|耿|满|弘|匡|国|文|寇|广|禄|阙|东|欧|沃|利|蔚|越|隆|师|巩|聂|晁|勾|敖|融|冷|辛|阚|那|简|饶|空|曾|毋|沙|养|鞠|须|丰|巢|关|蒯|相|查|后|荆|红|游|竺|权|盖|益|桓|公)[\p{Han}·]{1,3})(?:说|问|答|道|在|去|是|把|被|对|和|与|跟|向|先生|女士|老师|医生|队长|警官|律师|教授|总|哥|姐|叔|姨|爷|奶)`)
)

var subtitleNegationTerms = []string{
	"不得不", "绝不", "决不", "从不", "从未", "毫不", "毫无", "无法", "不能", "不会", "不要", "不用", "不必", "不曾", "未必", "并非", "没有", "禁止", "拒绝", "否认", "否定", "难以", "永不", "没", "无", "未", "非", "别", "勿", "莫", "不",
}

func runtimeRewriteFactsPreserved(before, after string) bool {
	for _, extract := range []func(string) []string{subtitleNumbers, subtitleNegations, subtitleProperNouns} {
		if !subtitleSameMultiset(extract(before), extract(after)) {
			return false
		}
	}
	return true
}

func subtitleNumbers(text string) []string {
	numbers := make([]string, 0)
	for _, token := range subtitleArabicNumberPattern.FindAllString(text, -1) {
		numbers = append(numbers, subtitleNormalizeNumber(token))
	}
	for _, token := range subtitleChineseNumberPattern.FindAllString(text, -1) {
		trimmed := strings.TrimPrefix(token, "第")
		if strings.HasPrefix(token, "第") || subtitleChineseNumberUnit(trimmed) || utf8.RuneCountInString(trimmed) > 1 {
			numbers = append(numbers, "中:"+token)
		}
	}
	sort.Strings(numbers)
	return numbers
}

func subtitleChineseNumberUnit(token string) bool {
	last, _ := utf8.DecodeLastRuneInString(token)
	if strings.ContainsRune("％个只条次年月日号天秒岁元块米层集部位名倍人本张首段种项封件台辆场期周", last) {
		return true
	}
	return strings.HasSuffix(token, "小时") || strings.HasSuffix(token, "分钟") || strings.HasSuffix(token, "公里") || strings.HasSuffix(token, "星期")
}

func subtitleNormalizeNumber(token string) string {
	var result strings.Builder
	for _, r := range token {
		if r >= '０' && r <= '９' {
			r = '0' + (r - '０')
		}
		if r == '％' {
			r = '%'
		}
		result.WriteRune(r)
	}
	return result.String()
}

func subtitleNegations(text string) []string {
	terms := make([]string, 0)
	for offset := 0; offset < len(text); {
		matched := ""
		for _, term := range subtitleNegationTerms {
			if strings.HasPrefix(text[offset:], term) && len(term) > len(matched) {
				matched = term
			}
		}
		if matched != "" {
			terms = append(terms, matched)
			offset += len(matched)
			continue
		}
		_, size := utf8.DecodeRuneInString(text[offset:])
		offset += size
	}
	sort.Strings(terms)
	return terms
}

func subtitleProperNouns(text string) []string {
	nouns := make([]string, 0)
	for _, match := range subtitleBookTitlePattern.FindAllStringSubmatch(text, -1) {
		if len(match) == 2 && strings.TrimSpace(match[1]) != "" {
			nouns = append(nouns, "作品:"+strings.TrimSpace(match[1]))
		}
	}
	for _, token := range subtitleLatinProperPattern.FindAllString(text, -1) {
		for _, r := range token {
			if unicode.IsUpper(r) {
				nouns = append(nouns, "西文:"+token)
				break
			}
		}
	}
	nouns = append(nouns, subtitleMentionPattern.FindAllString(text, -1)...)
	for _, token := range subtitleOrganizationPattern.FindAllString(text, -1) {
		nouns = append(nouns, "机构:"+token)
	}
	for _, match := range subtitleChineseNamePattern.FindAllStringSubmatch(text, -1) {
		if len(match) == 2 {
			nouns = append(nouns, "人名:"+match[1])
		}
	}
	sort.Strings(nouns)
	return nouns
}

func subtitleSameMultiset(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	left = append([]string(nil), left...)
	right = append([]string(nil), right...)
	sort.Strings(left)
	sort.Strings(right)
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}
