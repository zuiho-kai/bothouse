package core

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type followEvidence struct {
	Promise  string
	Trigger  string
	Due      time.Time
	Result   string
	Plan     string
	Actor    string
	Check    time.Time
	Failure  string
	Risk     string
	Decision string
}

var (
	followQuoted   = regexp.MustCompile(`「[^」]*」|『[^』]*』|“[^”]*”|‘[^’]*’|"[^"]*"|'[^']*'|(?ms)^\s*~~~.*?(?:^\s*~~~|\z)`)
	followSkip     = regexp.MustCompile(`^(?:>|＞|引用|原话|示例|例如|比如|假设|如果|假如|请你|你说|他说|她说|用户说|不要|不用|不会|无需|别|并非|不是)|不承诺|不保证|没说|不能保证|[?？]|(?:吗|呢)$`)
	followEmpty    = regexp.MustCompile(`(?i)^(?:无|暂无|没有|未定|待定|未知|无须|无需|不用|不需要|待确认|无进展|无变化|无结果|稍后|继续|等|等待|还在等|静默|NO_REPLY|none|n/a|tbd|[-…]+)$|^(?:等待|等外部|继续等|还在等|仍在等|正在等|还没|尚未|未完成|没完成|暂无|没有|先等|静默|待命|<)`)
	followPromise  = regexp.MustCompile(`(登录|做完|弄好|搞定|完成后|处理完|跑完|查完|修好|验证完|有结果|有进展|出结果|合并后|结束后|稍后|回头|一会儿?|晚点|分钟[内后]|小时[内后]|\d:\d\d[前后]?|我会|我再|本龙会)(?:之后|以后|了|后)?(?:我|本龙)?(?:就|马上|立刻|会|再|主动|第一时间)*(?:告诉你|通知你|回复你|回你|向你汇报|给你(?:发|回|反馈|汇报|结果|答复|消息|交付)|跟你(?:说|汇报|同步)|汇报|报告|反馈)`)
	followFailed   = regexp.MustCompile(`失败|报错|超时|卡住|未通过|没通过|被拒绝|无法完成|(?i:\b(?:timeout|failed|oom)\b)`)
	followDone     = regexp.MustCompile(`^(?:我|本龙)?(?:已(?:经)?(?:完成|交付|修复|提交|生成|上传|合并|通过|发出|解决|验证)|测试通过|验证通过|修好了|做完了|跑通了)|(?:测试|用例|检查)全部通过`)
	followNext     = regexp.MustCompile(`^(?:下一步|接下来)?(?:由)?(?:([\p{Han}a-zA-Z0-9_@-]{1,16}?)负责|(我|本龙)来)(.+)$`)
	followDenied   = regexp.MustCompile(`(?:不|没|未|无)(?:会|要|再|是|能|有|曾|发生|出现|打算|需要|代表|意味着|说过|说|承诺|答应|让我|让我说)*(?:做完|告诉你|通知你|失败|报错|超时|卡住|完成|通过了|发现风险)|(?:不|没|未)(?:承诺|答应|保证)|(?:还在|仍在|正在|继续)(?:跑|处理|执行|进行|处理中)|^(?:等结果|等通知|等回复|等消息|稍等|再等等|待检查|待执行|处理中|进行中|待补充|未产出|无须处理|无风险|无遗漏|无失败|无异常|一切正常)$`)
	followPrivate  = regexp.MustCompile(`(?i)https?://\S+|(?:token|secret|password|passwd|api[_ -]?key|bearer|cookie|authorization|密钥|密码|口令|令牌|私钥|凭据|验证码|sk-|gh[pousr]_|github_pat_).*|[\w.+-]+@[\w.-]+|[a-z0-9_/-]{24,}|\d{10,}`)
	followVariable = regexp.MustCompile(`(?:第?\d+次|第?[一二三四五六七八九十两]+次|再次|又|仍然|依然|重复|连续|还是|仍|再度|\d+|[\s\p{P}]+)`)
	followClock    = regexp.MustCompile(`(?:^|[^0-9])((?:\d{4}-)?\d{1,2}-\d{1,2} |今天|明天|今晚)?(\d{1,2})[:：](\d{2})(?:[^0-9]|$)`)
	followDelay    = regexp.MustCompile(`(\d{1,5}|半|一|两|二|三|五|十|十五|二十|三十)\s*(个?小时|分钟|min\b|[mh]\b)`)
)

func followTime(text string, now time.Time) time.Time {
	if match := followClock.FindStringSubmatch(text); match != nil {
		day := now
		if strings.Contains(match[1], "-") {
			date := strings.TrimSpace(match[1])
			if strings.Count(date, "-") == 1 {
				date = strconv.Itoa(now.Year()) + "-" + date
			}
			parsed, err := time.ParseInLocation("2006-1-2", date, now.Location())
			if err != nil {
				return time.Time{}
			}
			day = parsed
		} else if match[1] == "明天" {
			day = day.AddDate(0, 0, 1)
		}
		hour, _ := strconv.Atoi(match[2])
		minute, _ := strconv.Atoi(match[3])
		if hour > 23 || minute > 59 {
			return time.Time{}
		}
		at := time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, now.Location())
		if match[1] == "" && !at.After(now) {
			at = at.AddDate(0, 0, 1)
		}
		if at.After(now) {
			return at
		}
	} else if match := followDelay.FindStringSubmatch(text); match != nil {
		count, err := strconv.Atoi(match[1])
		if err != nil {
			count = map[string]int{"一": 1, "两": 2, "二": 2, "三": 3, "五": 5, "十": 10, "十五": 15, "二十": 20, "三十": 30}[match[1]]
		}
		unit := time.Minute
		if strings.HasSuffix(match[2], "小时") || match[2] == "h" {
			unit = time.Hour
		}
		delay := time.Duration(count) * unit
		if match[1] == "半" {
			delay = unit / 2
		}
		if delay > 0 {
			return now.Add(delay)
		}
	}
	return time.Time{}
}

func parseFollowEvidence(text string, now time.Time) followEvidence {
	var evidence followEvidence
	var due time.Time
	text = followQuoted.ReplaceAllString(StripCode(text), " ")
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimLeft(strings.ReplaceAll(line, "**", ""), " \t-*•")
		if IsSilentReply(line) || followSkip.MatchString(line) {
			continue
		}
		for _, raw := range strings.FieldsFunc(line, func(char rune) bool { return strings.ContainsRune("。；;！!，,|", char) }) {
			part := strings.TrimSpace(followPrivate.ReplaceAllString(RedactDiagnosticSecrets(raw), "***"))
			if part == "" || followSkip.MatchString(part) || IsSilentReply(part) {
				continue
			}
			label, value, found := strings.Cut(strings.Replace(part, "：", ":", 1), ":")
			if !found || strings.ContainsAny(label, "0123456789") {
				label, value = "", part
			}
			label = strings.Trim(label, " 【】[]")
			value = strings.TrimSpace(value)
			if value == "" || value == "***" || followEmpty.MatchString(value) || followSkip.MatchString(value) || followDenied.MatchString(value) {
				continue
			}
			value = truncateRunes(value, 160)
			switch label {
			case "承诺", "跟进承诺":
				evidence.Promise = value
			case "触发", "触发条件", "触发事件":
				evidence.Trigger = value
			case "截止", "期限", "截止时间", "到期":
				due = followTime(value, now)
			case "下一步", "计划", "下一步行动":
				evidence.Plan = value
				if match := followNext.FindStringSubmatch(value); match != nil && evidence.Actor == "" {
					evidence.Actor = match[1] + match[2]
				}
			case "执行人", "负责人", "执行者":
				evidence.Actor = value
			case "检查时间", "检查", "复查", "再看", "复查时间", "下次检查", "回查":
				evidence.Check = followTime(value, now)
			case "风险", "遗漏", "漏项", "隐患", "改进", "改进机会", "优化机会":
				if evidence.Risk != "" {
					evidence.Risk += "；"
				}
				evidence.Risk = truncateRunes(evidence.Risk+label+"："+value, 240)
			case "决策", "决定", "拍板", "需拍板", "需要拍板", "待决策":
				evidence.Decision = value
			case "成果", "结果", "交付", "产物", "证据", "失败", "失败原因", "重复失败", "错误", "":
				evidence.readFollowStatement(label, value, now)
			}
		}
	}
	if evidence.Promise != "" {
		if due.IsZero() {
			due = followTime(evidence.Promise, now)
		}
		if due.IsZero() {
			due = now.Add(30 * time.Minute)
		}
		evidence.Due = due
	}
	return evidence
}

func (evidence *followEvidence) readFollowStatement(label, value string, now time.Time) {
	switch {
	case followFailed.MatchString(label+value) || label == "错误":
		key := followVariable.ReplaceAllString(strings.ToLower(value), "")
		digest := sha256.Sum256([]byte(key))
		evidence.Failure = hex.EncodeToString(digest[:12])
	case followPromise.MatchString(value):
		evidence.Promise = value
		if evidence.Trigger == "" {
			evidence.Trigger = followPromise.FindStringSubmatch(value)[1]
		}
	case label != "":
		evidence.Result = value
	case followDone.MatchString(value):
		evidence.Result = value
	case strings.Contains(value, "复查") || strings.Contains(value, "再看") || strings.Contains(value, "检查") || strings.Contains(value, "回查"):
		if at := followTime(value, now); !at.IsZero() {
			evidence.Check = at
		}
	case strings.HasPrefix(value, "发现风险"), strings.HasPrefix(value, "存在风险"), strings.HasPrefix(value, "遗漏了"), strings.HasPrefix(value, "漏了"), strings.HasPrefix(value, "可以改进"):
		evidence.Risk = value
	case strings.HasPrefix(value, "需要你拍板"), strings.HasPrefix(value, "请你决定"), strings.HasPrefix(value, "我决定"):
		evidence.Decision = value
	default:
		if match := followNext.FindStringSubmatch(value); match != nil && !followEmpty.MatchString(match[3]) {
			evidence.Actor, evidence.Plan = match[1]+match[2], match[3]
		}
	}
}
