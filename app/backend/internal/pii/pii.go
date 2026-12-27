package pii

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/CarlosAlexandredevv/TokenGate/internal/provider"
)

const (
	PolicyOff    = "off"
	PolicyBlock  = "block"
	PolicyRedact = "redact"

	TypeCNPJ       = "cnpj"
	TypeCPF        = "cpf"
	TypeCreditCard = "credit_card"
	TypeEmail      = "email"
	TypePhone      = "phone"

	ActionOff      = "off"
	ActionNone     = "none"
	ActionBlocked  = "blocked"
	ActionRedacted = "redacted"
)

var (
	reFormattedCNPJ = regexp.MustCompile(`\d{2}\.\d{3}\.\d{3}/\d{4}-\d{2}`)
	reFormattedCPF  = regexp.MustCompile(`\d{3}\.\d{3}\.\d{3}-\d{2}`)
	reEmail         = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	reDigitRun      = regexp.MustCompile(`\d+(?:[ -]\d+)*`)
	rePlainCNPJ     = regexp.MustCompile(`\d{14}`)
	rePlainCPF      = regexp.MustCompile(`\d{11}`)
	reBRPhone       = regexp.MustCompile(`(?:\+?55[ -]?)?(?:\([1-9]{2}\)[ -]?|[1-9]{2}[ -]?)(?:9\d{4}[ -]?\d{4}|[2-5]\d{3}[ -]?\d{4})`)
	reE164Run       = regexp.MustCompile(`\+\d+(?:[ -]\d+)*`)
	reGroupDigits   = regexp.MustCompile(`\d+`)

	cnpjWeights1 = [...]int{5, 4, 3, 2, 9, 8, 7, 6, 5, 4, 3, 2}
	cnpjWeights2 = [...]int{6, 5, 4, 3, 2, 9, 8, 7, 6, 5, 4, 3, 2}
)

// Result summarizes PII guardrail evaluation for a chat request.
// It never exposes raw matched PII values outside forwarded Messages.
type Result struct {
	Evaluated bool
	Action    string
	Count     int
	Types     []string
	Messages  []provider.Message
}

type span struct {
	start int
	end   int
}

type candidate struct {
	start      int
	end        int
	priority   int
	typ        string
	normalized string
}

// ParsePolicy trims and lowercases raw, accepting only off, block, or redact.
func ParsePolicy(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case PolicyOff:
		return PolicyOff, nil
	case PolicyBlock:
		return PolicyBlock, nil
	case PolicyRedact:
		return PolicyRedact, nil
	default:
		return "", fmt.Errorf("invalid pii_policy %q: must be one of off, block, redact", raw)
	}
}

// EffectivePolicy returns the key override when non-nil and non-blank,
// otherwise defaultPolicy (falling back to off if blank).
func EffectivePolicy(keyPolicy *string, defaultPolicy string) string {
	if keyPolicy != nil {
		if trimmed := strings.ToLower(strings.TrimSpace(*keyPolicy)); trimmed != "" {
			return trimmed
		}
	}
	if trimmed := strings.ToLower(strings.TrimSpace(defaultPolicy)); trimmed != "" {
		return trimmed
	}
	return PolicyOff
}

// Evaluate applies policy across all messages.
// Unknown non-empty policies fail closed as PolicyBlock.
func Evaluate(messages []provider.Message, policy string) Result {
	normalized := strings.ToLower(strings.TrimSpace(policy))
	if normalized == "" || normalized == PolicyOff {
		return Result{
			Evaluated: true,
			Action:    ActionOff,
			Messages:  messages,
		}
	}
	if normalized != PolicyRedact {
		normalized = PolicyBlock
	}

	perMsg := make([][]candidate, len(messages))
	seenTypes := make(map[string]struct{})
	total := 0
	for i, msg := range messages {
		matches := detect(msg.Content)
		if len(matches) == 0 {
			continue
		}
		perMsg[i] = matches
		total += len(matches)
		for _, m := range matches {
			seenTypes[m.typ] = struct{}{}
		}
	}

	if total == 0 {
		return Result{
			Evaluated: true,
			Action:    ActionNone,
			Messages:  messages,
		}
	}

	types := make([]string, 0, len(seenTypes))
	for typ := range seenTypes {
		types = append(types, typ)
	}
	sort.Strings(types)

	if normalized == PolicyBlock {
		return Result{
			Evaluated: true,
			Action:    ActionBlocked,
			Count:     total,
			Types:     types,
			Messages:  messages,
		}
	}

	redacted := make([]provider.Message, len(messages))
	copy(redacted, messages)
	placeholders := make(map[string]string)
	counters := make(map[string]int)

	for i, matches := range perMsg {
		if len(matches) == 0 {
			continue
		}
		src := messages[i].Content
		var b strings.Builder
		cursor := 0
		for _, m := range matches {
			b.WriteString(src[cursor:m.start])
			key := m.typ + ":" + m.normalized
			ph, ok := placeholders[key]
			if !ok {
				counters[m.typ]++
				ph = "[" + strings.ToUpper(m.typ) + "_" + strconv.Itoa(counters[m.typ]) + "]"
				placeholders[key] = ph
			}
			b.WriteString(ph)
			cursor = m.end
		}
		b.WriteString(src[cursor:])
		redacted[i].Content = b.String()
	}

	return Result{
		Evaluated: true,
		Action:    ActionRedacted,
		Count:     total,
		Types:     types,
		Messages:  redacted,
	}
}

func detect(text string) []candidate {
	var cands []candidate

	// Priority 1: formatted CNPJ, formatted CPF, email.
	for _, idx := range reFormattedCNPJ.FindAllStringIndex(text, -1) {
		if !hasDigitBoundaries(text, idx[0], idx[1]) {
			continue
		}
		digits := digitsOnly(text[idx[0]:idx[1]])
		if validCNPJ(digits) {
			cands = append(cands, candidate{start: idx[0], end: idx[1], priority: 1, typ: TypeCNPJ, normalized: digits})
		}
	}
	for _, idx := range reFormattedCPF.FindAllStringIndex(text, -1) {
		if !hasDigitBoundaries(text, idx[0], idx[1]) {
			continue
		}
		digits := digitsOnly(text[idx[0]:idx[1]])
		if validCPF(digits) {
			cands = append(cands, candidate{start: idx[0], end: idx[1], priority: 1, typ: TypeCPF, normalized: digits})
		}
	}
	for _, idx := range reEmail.FindAllStringIndex(text, -1) {
		norm := strings.ToLower(strings.TrimSpace(text[idx[0]:idx[1]]))
		cands = append(cands, candidate{start: idx[0], end: idx[1], priority: 1, typ: TypeEmail, normalized: norm})
	}

	// Priority 2: credit card windows inside maximal separator-delimited digit runs.
	for _, run := range reDigitRun.FindAllStringIndex(text, -1) {
		if !hasDigitBoundaries(text, run[0], run[1]) {
			continue
		}
		groups := digitGroups(text, run[0], run[1])
		for i := 0; i < len(groups); i++ {
			var b strings.Builder
			containsIdentifierGroup := false
			for j := i; j < len(groups); j++ {
				g := text[groups[j].start:groups[j].end]
				if validCPF(g) || validCNPJ(g) {
					containsIdentifierGroup = true
				}
				if j > i && containsIdentifierGroup {
					break
				}
				b.WriteString(g)
				n := b.Len()
				if n > 19 {
					break
				}
				if n < 13 {
					continue
				}
				winStart := groups[i].start
				winEnd := groups[j].end
				if winStart > 0 && text[winStart-1] == '+' && n <= 15 {
					continue
				}
				digits := b.String()
				if validLuhn(digits) {
					cands = append(cands, candidate{start: winStart, end: winEnd, priority: 2, typ: TypeCreditCard, normalized: digits})
				}
			}
		}
	}

	// Priority 3: unformatted CNPJ.
	for _, idx := range rePlainCNPJ.FindAllStringIndex(text, -1) {
		if !hasDigitBoundaries(text, idx[0], idx[1]) {
			continue
		}
		digits := text[idx[0]:idx[1]]
		if validCNPJ(digits) {
			cands = append(cands, candidate{start: idx[0], end: idx[1], priority: 3, typ: TypeCNPJ, normalized: digits})
		}
	}

	// Priority 4: unformatted CPF.
	for _, idx := range rePlainCPF.FindAllStringIndex(text, -1) {
		if !hasDigitBoundaries(text, idx[0], idx[1]) {
			continue
		}
		digits := text[idx[0]:idx[1]]
		if validCPF(digits) {
			cands = append(cands, candidate{start: idx[0], end: idx[1], priority: 4, typ: TypeCPF, normalized: digits})
		}
	}

	// Priority 5: BR phones and international E.164 windows.
	for _, idx := range reBRPhone.FindAllStringIndex(text, -1) {
		if !hasDigitBoundaries(text, idx[0], idx[1]) {
			continue
		}
		raw := text[idx[0]:idx[1]]
		if raw[0] != '+' && idx[0] > 0 && text[idx[0]-1] == '+' {
			continue
		}
		if !hasPhoneDelimiter(raw) {
			continue
		}
		digits := digitsOnly(raw)
		if allSameDigit(digits) {
			continue
		}
		cands = append(cands, candidate{start: idx[0], end: idx[1], priority: 5, typ: TypePhone, normalized: digits})
	}
	for _, run := range reE164Run.FindAllStringIndex(text, -1) {
		if run[0] > 0 && (isDigit(text[run[0]-1]) || text[run[0]-1] == '+') {
			continue
		}
		if run[1] < len(text) && isDigit(text[run[1]]) {
			continue
		}
		groups := digitGroups(text, run[0]+1, run[1])
		var b strings.Builder
		for j := 0; j < len(groups); j++ {
			b.WriteString(text[groups[j].start:groups[j].end])
			n := b.Len()
			if n > 15 {
				break
			}
			if n >= 10 {
				digits := b.String()
				if allSameDigit(digits) {
					continue
				}
				cands = append(cands, candidate{start: run[0], end: groups[j].end, priority: 5, typ: TypePhone, normalized: digits})
			}
		}
	}

	if len(cands) == 0 {
		return nil
	}

	sort.Slice(cands, func(i, j int) bool {
		if cands[i].priority != cands[j].priority {
			return cands[i].priority < cands[j].priority
		}
		li := cands[i].end - cands[i].start
		lj := cands[j].end - cands[j].start
		if li != lj {
			return li > lj
		}
		return cands[i].start < cands[j].start
	})

	accepted := make([]candidate, 0, len(cands))
	for _, c := range cands {
		overlap := false
		for _, a := range accepted {
			if !(c.end <= a.start || c.start >= a.end) {
				overlap = true
				break
			}
		}
		if !overlap {
			accepted = append(accepted, c)
		}
	}

	sort.Slice(accepted, func(i, j int) bool {
		return accepted[i].start < accepted[j].start
	})
	return accepted
}

func digitGroups(text string, start, end int) []span {
	raw := reGroupDigits.FindAllStringIndex(text[start:end], -1)
	groups := make([]span, len(raw))
	for i, r := range raw {
		groups[i] = span{start: start + r[0], end: start + r[1]}
	}
	return groups
}

func hasDigitBoundaries(text string, start, end int) bool {
	if start > 0 && isDigit(text[start-1]) {
		return false
	}
	if end < len(text) && isDigit(text[end]) {
		return false
	}
	return true
}

func isDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func hasPhoneDelimiter(s string) bool {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '+', '(', ')', ' ', '-':
			return true
		}
	}
	return false
}

func digitsOnly(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if isDigit(s[i]) {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func allSameDigit(digits string) bool {
	for i := 1; i < len(digits); i++ {
		if digits[i] != digits[0] {
			return false
		}
	}
	return len(digits) > 0
}

func validCPF(digits string) bool {
	if len(digits) != 11 || allSameDigit(digits) {
		return false
	}
	var sum int
	for i := 0; i < 9; i++ {
		sum += int(digits[i]-'0') * (10 - i)
	}
	d1 := (sum * 10) % 11
	if d1 == 10 {
		d1 = 0
	}
	if d1 != int(digits[9]-'0') {
		return false
	}
	sum = 0
	for i := 0; i < 10; i++ {
		sum += int(digits[i]-'0') * (11 - i)
	}
	d2 := (sum * 10) % 11
	if d2 == 10 {
		d2 = 0
	}
	return d2 == int(digits[10]-'0')
}

func validCNPJ(digits string) bool {
	if len(digits) != 14 || allSameDigit(digits) {
		return false
	}
	var sum int
	for i := 0; i < 12; i++ {
		sum += int(digits[i]-'0') * cnpjWeights1[i]
	}
	rem := sum % 11
	d1 := 0
	if rem >= 2 {
		d1 = 11 - rem
	}
	if d1 != int(digits[12]-'0') {
		return false
	}
	sum = 0
	for i := 0; i < 13; i++ {
		sum += int(digits[i]-'0') * cnpjWeights2[i]
	}
	rem = sum % 11
	d2 := 0
	if rem >= 2 {
		d2 = 11 - rem
	}
	return d2 == int(digits[13]-'0')
}

func validLuhn(digits string) bool {
	if len(digits) < 13 || len(digits) > 19 || allSameDigit(digits) {
		return false
	}
	sum := 0
	alt := false
	for i := len(digits) - 1; i >= 0; i-- {
		d := int(digits[i] - '0')
		if alt {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		alt = !alt
	}
	return sum%10 == 0
}
