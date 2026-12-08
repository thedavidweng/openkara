package lyrics

import "strings"

var kanaRoman = map[rune]string{
	'あ': "a", 'い': "i", 'う': "u", 'え': "e", 'お': "o",
	'か': "ka", 'き': "ki", 'く': "ku", 'け': "ke", 'こ': "ko",
	'さ': "sa", 'し': "shi", 'す': "su", 'せ': "se", 'そ': "so",
	'た': "ta", 'ち': "chi", 'つ': "tsu", 'て': "te", 'と': "to",
	'な': "na", 'に': "ni", 'ぬ': "nu", 'ね': "ne", 'の': "no",
	'は': "ha", 'ひ': "hi", 'ふ': "fu", 'へ': "he", 'ほ': "ho",
	'ま': "ma", 'み': "mi", 'む': "mu", 'め': "me", 'も': "mo",
	'や': "ya", 'ゆ': "yu", 'よ': "yo",
	'ら': "ra", 'り': "ri", 'る': "ru", 'れ': "re", 'ろ': "ro",
	'わ': "wa", 'を': "wo", 'ん': "n",
	'が': "ga", 'ぎ': "gi", 'ぐ': "gu", 'げ': "ge", 'ご': "go",
	'ざ': "za", 'じ': "ji", 'ず': "zu", 'ぜ': "ze", 'ぞ': "zo",
	'だ': "da", 'ぢ': "ji", 'づ': "zu", 'で': "de", 'ど': "do",
	'ば': "ba", 'び': "bi", 'ぶ': "bu", 'べ': "be", 'ぼ': "bo",
	'ぱ': "pa", 'ぴ': "pi", 'ぷ': "pu", 'ぺ': "pe", 'ぽ': "po",
	'ぁ': "a", 'ぃ': "i", 'ぅ': "u", 'ぇ': "e", 'ぉ': "o",
	'ゃ': "ya", 'ゅ': "yu", 'ょ': "yo",
	'ア': "a", 'イ': "i", 'ウ': "u", 'エ': "e", 'オ': "o",
	'カ': "ka", 'キ': "ki", 'ク': "ku", 'ケ': "ke", 'コ': "ko",
	'サ': "sa", 'シ': "shi", 'ス': "su", 'セ': "se", 'ソ': "so",
	'タ': "ta", 'チ': "chi", 'ツ': "tsu", 'テ': "te", 'ト': "to",
	'ナ': "na", 'ニ': "ni", 'ヌ': "nu", 'ネ': "ne", 'ノ': "no",
	'ハ': "ha", 'ヒ': "hi", 'フ': "fu", 'ヘ': "he", 'ホ': "ho",
	'マ': "ma", 'ミ': "mi", 'ム': "mu", 'メ': "me", 'モ': "mo",
	'ヤ': "ya", 'ユ': "yu", 'ヨ': "yo",
	'ラ': "ra", 'リ': "ri", 'ル': "ru", 'レ': "re", 'ロ': "ro",
	'ワ': "wa", 'ヲ': "wo", 'ン': "n",
	'ガ': "ga", 'ギ': "gi", 'グ': "gu", 'ゲ': "ge", 'ゴ': "go",
	'ザ': "za", 'ジ': "ji", 'ズ': "zu", 'ゼ': "ze", 'ゾ': "zo",
	'ダ': "da", 'ヂ': "ji", 'ヅ': "zu", 'デ': "de", 'ド': "do",
	'バ': "ba", 'ビ': "bi", 'ブ': "bu", 'ベ': "be", 'ボ': "bo",
	'パ': "pa", 'ピ': "pi", 'プ': "pu", 'ペ': "pe", 'ポ': "po",
	'ァ': "a", 'ィ': "i", 'ゥ': "u", 'ェ': "e", 'ォ': "o",
	'ャ': "ya", 'ュ': "yu", 'ョ': "yo",
}

var commonHanRoman = map[rune]string{
	'我': "wo", '你': "ni", '他': "ta", '她': "ta", '爱': "ai", '愛': "ai", '心': "xin",
	'人': "ren", '是': "shi", '不': "bu", '了': "le", '在': "zai", '有': "you", '和': "he",
	'就': "jiu", '都': "dou", '而': "er", '及': "ji", '与': "yu", '着': "zhe", '或': "huo",
	'一': "yi", '二': "er", '三': "san", '四': "si", '五': "wu", '六': "liu", '七': "qi", '八': "ba", '九': "jiu", '十': "shi",
	'天': "tian", '夜': "ye", '空': "kong", '星': "xing", '月': "yue", '风': "feng", '風': "feng", '花': "hua",
	'梦': "meng", '夢': "meng", '泪': "lei", '淚': "lei", '歌': "ge", '声': "sheng", '聲': "sheng",
	'世': "shi", '界': "jie", '时': "shi", '時': "shi", '间': "jian", '間': "jian", '回': "hui", '忆': "yi", '憶': "yi",
	'想': "xiang", '念': "nian", '恋': "lian", '戀': "lian", '情': "qing", '手': "shou", '眼': "yan", '光': "guang",
	'今': "jin", '明': "ming", '昨': "zuo", '日': "ri", '生': "sheng", '命': "ming", '永': "yong", '远': "yuan", '遠': "yuan",
	'君': "jun", '僕': "boku", '私': "si", '谁': "shei", '誰': "shei", '什': "shen", '么': "me", '麼': "me",
	'中': "zhong", '国': "guo", '國': "guo", '本': "ben", '韩': "han", '韓': "han",
	'悲': "bei", '伤': "shang", '傷': "shang", '快': "kuai", '乐': "le", '樂': "le", '寂': "ji", '寞': "mo",
	'好': "hao", '坏': "huai", '壞': "huai", '真': "zhen", '假': "jia", '美': "mei", '丽': "li", '麗': "li",
	'走': "zou", '停': "ting", '等': "deng", '待': "dai", '离': "li", '離': "li", '开': "kai", '開': "kai",
	'来': "lai", '來': "lai", '去': "qu", '看': "kan", '见': "jian", '見': "jian", '听': "ting", '聽': "ting",
	'说': "shuo", '說': "shuo", '话': "hua", '話': "hua", '唱': "chang", '跳': "tiao", '舞': "wu",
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
				if next, ok := kanaRoman[runes[i+1]]; ok && next != "" {
					out.WriteByte(next[0])
					continue
				}
			}
			continue
		}
		if r == 'ー' {
			continue
		}
		if roman, ok := kanaRoman[r]; ok {
			if (r == 'き' || r == 'キ' || r == 'し' || r == 'シ' || r == 'ち' || r == 'チ' || r == 'に' || r == 'ニ' || r == 'ひ' || r == 'ヒ' || r == 'み' || r == 'ミ' || r == 'り' || r == 'リ' || r == 'ぎ' || r == 'ギ' || r == 'じ' || r == 'ジ' || r == 'び' || r == 'ビ' || r == 'ぴ' || r == 'ピ') && i+1 < len(runes) {
				if small, isSmall := kanaRoman[runes[i+1]]; isSmall && (runes[i+1] == 'ゃ' || runes[i+1] == 'ゅ' || runes[i+1] == 'ょ' || runes[i+1] == 'ャ' || runes[i+1] == 'ュ' || runes[i+1] == 'ョ') {
					base := strings.TrimSuffix(roman, "i")
					out.WriteString(base + small)
					i++
					continue
				}
			}
			out.WriteString(roman)
			continue
		}
		if r >= 0xAC00 && r <= 0xD7A3 {
			syllable := int(r - 0xAC00)
			initial := syllable / (21 * 28)
			medial := (syllable % (21 * 28)) / 28
			final := syllable % 28
			out.WriteString(hangulInitial[initial] + hangulMedial[medial] + hangulFinal[final])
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
			continue
		}
		out.WriteRune(r)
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
