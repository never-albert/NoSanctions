package main

// Безопасная выжимка вывода «ipatool --debug» для журнала.
//
// Полный вывод --debug содержит служебные данные входа (тела запросов, токены, dsid) — его в журнал
// писать нельзя. Но чтобы понять, чем ответ Apple на неверный пароль отличается от запроса кода,
// нужна сама последовательность обмена. Поэтому из вывода берём только:
//   - адреса Apple без параметров (что за запрос);
//   - коды ответа HTTP;
//   - значения нескольких известных полей-ошибок (failureType, customerMessage, status, ec, em …);
//   - названия остальных полей ответа (только названия, без значений).
// Всё остальное отбрасывается. Строка с любым «опасным» словом пропускается целиком.

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const digestMaxLines = 60

var (
	reDigestURL  = regexp.MustCompile(`https?://[^\s"'<>)\]]+`)
	reDigestHTTP = regexp.MustCompile(`(?i)\bHTTP/\d(?:\.\d)?\s+(\d{3})\b|\b(?:http[ _-]?code|status[ _-]?code|response[ _-]?code|http[ _-]?status)\b\W{0,3}(\d{3})\b`)

	// разрешённые поля: значение попадёт в журнал
	digestKeys = `failureType|customerMessage|status|ec|em|errorCode|errorMessage|errorMessageKey|authType|message|title`

	// <key>ec</key><string>…</string> / <integer> / <true/> / <false/>
	reDigestPlist = regexp.MustCompile(`<key>(` + digestKeys + `)</key>\s*(?:<(?:string|integer|real)>([^<]*)<|<(true|false)\s*/>|<string\s*/>())`)
	// "ec":"…" / "status": 200 / ec=… / ec: …
	reDigestKV = regexp.MustCompile(`(?:^|[\s,{"'])(` + digestKeys + `)"?\s*[:=]\s*(?:"([^"]*)"|([^\s,"<>}]*))`)

	// названия полей: <key>name</key> и "name":
	reDigestKeyName = regexp.MustCompile(`<key>([A-Za-z][A-Za-z0-9_.-]{0,40})</key>|"([A-Za-z][A-Za-z0-9_.-]{0,40})"\s*:`)

	// для названий полей и адресов — строже; для значений и строк — без слова «password»,
	// потому что именно оно есть в тексте «Apple ID или пароль введены неверно» (сам пароль вырезает mask)
	reDigestDangerName = regexp.MustCompile(`(?i)password|passwd|token|dsid|cookie|authorization|passcode|secret|guid|\bxp_|bearer|keychain`)
	reDigestDanger     = regexp.MustCompile(`(?i)token|dsid|cookie|authorization|passcode|secret|guid|\bxp_|bearer|keychain`)
	reDigestDigits     = regexp.MustCompile(`\d{6,}`)
	reDigestHexish     = regexp.MustCompile(`^[0-9A-Za-z_=+/-]{28,}$`) // длинная «каша» без точек — похоже на токен
	reDigestHasDigit   = regexp.MustCompile(`\d`)
	reDigestSeg        = regexp.MustCompile(`^[A-Za-z0-9._~-]{0,40}$`) // обычный кусок пути; остальное — прячем
)

// debugDigest возвращает безопасную выжимку вывода --debug (по строке на событие, по порядку).
func debugDigest(out string) []string {
	// События ищем по всему тексту и упорядочиваем по месту в выводе.
	raw := strings.ReplaceAll(reANSI.ReplaceAllString(strings.ReplaceAll(out, "\r", "\n"), ""), "\x00", "")
	type ev struct {
		pos  int
		text string
	}
	var evs []ev
	add := func(pos int, t string) { evs = append(evs, ev{pos, t}) }

	for _, m := range reDigestURL.FindAllStringIndex(raw, -1) {
		if u := safeAppleURL(raw[m[0]:m[1]]); u != "" {
			add(m[0], "адрес "+u)
		}
	}
	for _, m := range reDigestHTTP.FindAllStringSubmatchIndex(raw, -1) {
		code := ""
		for _, g := range []int{2, 4} {
			if m[g] >= 0 {
				code = raw[m[g]:m[g+1]]
			}
		}
		if code != "" {
			add(m[0], "ответ HTTP "+code)
		}
	}
	for _, m := range reDigestPlist.FindAllStringSubmatchIndex(raw, -1) {
		key := raw[m[2]:m[3]]
		val := ""
		for _, g := range []int{4, 6} {
			if m[g] >= 0 {
				val = raw[m[g]:m[g+1]]
			}
		}
		if t := digestField(key, val); t != "" {
			add(m[0], t)
		}
	}
	for _, m := range reDigestKV.FindAllStringSubmatchIndex(raw, -1) {
		key := raw[m[2]:m[3]]
		val := ""
		for _, g := range []int{4, 6} {
			if m[g] >= 0 {
				val = raw[m[g]:m[g+1]]
			}
		}
		if t := digestField(key, val); t != "" {
			add(m[0], t)
		}
	}
	// события по порядку появления
	for i := 1; i < len(evs); i++ {
		for j := i; j > 0 && evs[j].pos < evs[j-1].pos; j-- {
			evs[j], evs[j-1] = evs[j-1], evs[j]
		}
	}
	var lines []string
	for _, e := range evs {
		if len(lines) > 0 && lines[len(lines)-1] == e.text {
			continue
		}
		lines = append(lines, e.text)
	}
	if len(lines) > digestMaxLines {
		lines = append(lines[:digestMaxLines], "… (дальше обрезано)")
	}
	// названия полей ответа — без значений
	seen := map[string]bool{}
	var names []string
	for _, m := range reDigestKeyName.FindAllStringSubmatch(raw, -1) {
		n := m[1] + m[2]
		if n == "" || seen[n] || reDigestDigits.MatchString(n) || reDigestDangerName.MatchString(n) {
			continue
		}
		seen[n] = true
		names = append(names, n)
		if len(names) >= 60 {
			break
		}
	}
	if len(names) > 0 {
		lines = append(lines, "поля в ответах: "+strings.Join(names, ", "))
	}
	return lines
}

// safeAppleURL оставляет схему, адрес Apple и путь без параметров; длинные «похожие на токен» куски пути прячет.
func safeAppleURL(s string) string {
	u, err := url.Parse(strings.TrimRight(s, ".,;"))
	if err != nil || u.Host == "" {
		return ""
	}
	h := strings.ToLower(u.Hostname())
	if !(strings.HasSuffix(h, ".apple.com") || h == "apple.com" || strings.HasSuffix(h, ".icloud.com") || strings.HasSuffix(h, ".mzstatic.com")) {
		return ""
	}
	parts := strings.Split(u.EscapedPath(), "/")
	if len(parts) > 8 {
		parts = parts[:8]
	}
	for i, p := range parts {
		if !reDigestSeg.MatchString(p) || len(p) > 24 && reDigestHexish.MatchString(p) && reDigestHasDigit.MatchString(p) || reDigestDigits.MatchString(p) || reDigestDangerName.MatchString(p) {
			parts[i] = "…"
		}
	}
	return u.Scheme + "://" + h + strings.Join(parts, "/")
}

// digestField оформляет значение разрешённого поля; слишком длинное и подозрительное не пропускает.
func digestField(key, val string) string {
	val = strings.TrimSpace(val)
	if len(val) > 120 {
		return key + "=(длинное значение, " + strconv.Itoa(len(val)) + " зн.)"
	}
	if reDigestDanger.MatchString(val) || reDigestDigits.MatchString(val) || reDigestHexish.MatchString(val) && reDigestHasDigit.MatchString(val) {
		return key + "=(скрыто)"
	}
	return key + "=" + `"` + val + `"`
}

// logDigest пишет выжимку в журнал: label — что за вход и какой этап.
func logDigest(label, debugOut string, took time.Duration) {
	lines := debugDigest(debugOut)
	logf("ответ Apple (%s): вывод %d байт за %s, событий %d — полный вывод не записывается", label, len(debugOut), took.Round(100*time.Millisecond), len(lines))
	for _, l := range lines {
		if reDigestDanger.MatchString(l) {
			continue
		}
		logf("    Apple: %s", l)
	}
}
