package lyrics

import "strings"

var kanaRoman = buildKanaRoman()
var commonHanRoman = buildHanRoman()

func buildKanaRoman() map[rune]string {
	hira := []rune("あいうえおかきくけこさしすせそたちつてとなにぬねのはひふへほまみむめもやゆよらりるれろわをんがぎぐげござじずぜぞだぢづでどばびぶべぼぱぴぷぺぽぁぃぅぇぉゃゅょ")
	romans := strings.Fields("a i u e o ka ki ku ke ko sa shi su se so ta chi tsu te to na ni nu ne no ha hi fu he ho ma mi mu me mo ya yu yo ra ri ru re ro wa wo n ga gi gu ge go za ji zu ze zo da ji zu de do ba bi bu be bo pa pi pu pe po a i u e o ya yu yo")
	out := make(map[rune]string, len(hira)*2)
	for i, r := range hira {
		out[r] = romans[i]
		out[r+0x60] = romans[i]
	}
	return out
}

func buildHanRoman() map[rune]string {
	const pairs = "我:wo 你:ni 他:ta 她:ta 爱:ai 愛:ai 心:xin 人:ren 是:shi 不:bu 了:le 在:zai 有:you 和:he 就:jiu 都:dou 而:er 及:ji 与:yu 着:zhe 或:huo 一:yi 二:er 三:san 四:si 五:wu 六:liu 七:qi 八:ba 九:jiu 十:shi 天:tian 夜:ye 空:kong 星:xing 月:yue 风:feng 風:feng 花:hua 梦:meng 夢:meng 泪:lei 淚:lei 歌:ge 声:sheng 聲:sheng 世:shi 界:jie 时:shi 時:shi 间:jian 間:jian 回:hui 忆:yi 憶:yi 想:xiang 念:nian 恋:lian 戀:lian 情:qing 手:shou 眼:yan 光:guang 今:jin 明:ming 昨:zuo 日:ri 生:sheng 命:ming 永:yong 远:yuan 遠:yuan 君:jun 僕:boku 私:si 谁:shei 誰:shei 什:shen 么:me 麼:me 中:zhong 国:guo 國:guo 本:ben 韩:han 韓:han 悲:bei 伤:shang 傷:shang 快:kuai 乐:le 樂:le 寂:ji 寞:mo 好:hao 坏:huai 壞:huai 真:zhen 假:jia 美:mei 丽:li 麗:li 走:zou 停:ting 等:deng 待:dai 离:li 離:li 开:kai 開:kai 来:lai 來:lai 去:qu 看:kan 见:jian 見:jian 听:ting 聽:ting 说:shuo 說:shuo 话:hua 話:hua 唱:chang 跳:tiao 舞:wu"
	out := map[rune]string{}
	for _, pair := range strings.Fields(pairs) {
		r, roman, ok := strings.Cut(pair, ":")
		if ok {
			out[[]rune(r)[0]] = roman
		}
	}
	return out
}

var hangulInitial = []string{"g", "kk", "n", "d", "tt", "r", "m", "b", "pp", "s", "ss", "", "j", "jj", "ch", "k", "t", "p", "h"}
var hangulMedial = []string{"a", "ae", "ya", "yae", "eo", "e", "yeo", "ye", "o", "wa", "wae", "oe", "yo", "u", "wo", "we", "wi", "yu", "eu", "ui", "i"}
var hangulFinal = []string{"", "g", "kk", "gs", "n", "nj", "nh", "d", "l", "lg", "lm", "lb", "ls", "lt", "lp", "lh", "m", "b", "bs", "s", "ss", "ng", "j", "ch", "k", "t", "p", "h"}

func Romanize(text, language string) string {
	language = strings.ToLower(strings.TrimSpace(language))
	var out strings.Builder
	runes := []rune(text)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if r == 'っ' || r == 'ッ' {
			if i+1 < len(runes) {
				if next := kanaRoman[runes[i+1]]; next != "" {
					out.WriteByte(next[0])
				}
			}
			continue
		}
		if r == 'ー' {
			continue
		}
		if roman, ok := kanaRoman[r]; ok {
			if strings.HasSuffix(roman, "i") && i+1 < len(runes) {
				if small, ok := kanaRoman[runes[i+1]]; ok && strings.ContainsRune("ゃゅょャュョ", runes[i+1]) {
					out.WriteString(strings.TrimSuffix(roman, "i") + small)
					i++
					continue
				}
			}
			out.WriteString(roman)
			continue
		}
		if r >= 0xAC00 && r <= 0xD7A3 {
			syllable := int(r - 0xAC00)
			out.WriteString(hangulInitial[syllable/(21*28)] + hangulMedial[syllable%(21*28)/28] + hangulFinal[syllable%28])
			continue
		}
		if roman, ok := commonHanRoman[r]; ok {
			if language == "japanese" || language == "ja" {
				switch r {
				case '君':
					roman = "kimi"
				case '僕':
					roman = "boku"
				case '私':
					roman = "watashi"
				}
			}
			out.WriteString(roman)
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}

func RomanizeLine(text, language string) string { return Romanize(text, language) }

func RomanizeLines(lines []string, language string) []string {
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = Romanize(line, language)
	}
	return out
}
