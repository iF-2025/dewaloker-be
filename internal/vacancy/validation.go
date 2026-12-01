package vacancy

import (
	"math"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

var (
	emailPattern   = regexp.MustCompile("(?i)[a-z0-9.!#$%&'*+/=?^_`{|}~-]+@[a-z0-9.-]+[.][a-z]{2,}")
	urlPattern     = regexp.MustCompile("(?i)https?://[^\\s<>]+")
	phonePattern   = regexp.MustCompile("(?:\\+62|08)[0-9 ()\\-.]{7,17}[0-9]")
	addressPattern = regexp.MustCompile("(?i)\\b(?:antar(?:kan)?|datang|langsung)\\b.{0,45}\\b(?:jalan|jl\\.?|kantor)\\s+\\S+")
)

var maximumLength = map[string]int{
	"position": 180, "company": 180, "location": 350,
	"requirements": 6000, "deadline": 40, "application": 1500,
}

func inspect(fields Fields) []Issue {
	issues := make([]Issue, 0)
	for _, name := range fieldNames {
		value := strings.TrimSpace(fields[name])
		if value == "" {
			issues = append(issues, Issue{name, "required", "Kolom ini belum terisi."})
		} else if len([]rune(value)) > maximumLength[name] {
			issues = append(issues, Issue{name, "too_long", "Teks melebihi batas panjang kolom."})
		}
	}
	if value := fields["deadline"]; value != "" {
		if parsed, err := time.Parse(time.DateOnly, value); err != nil || parsed.Format(time.DateOnly) != value || parsed.Year() < 1900 {
			issues = append(issues, Issue{"deadline", "invalid_date", "Masukkan tanggal yang valid dalam format YYYY-MM-DD."})
		}
	}
	if value := fields["application"]; value != "" && !hasDestination(value) {
		issues = append(issues, Issue{"application", "missing_destination", "Tambahkan email, tautan, nomor telepon, atau alamat penyerahan lamaran yang jelas."})
	}
	return issues
}

func hasDestination(text string) bool {
	for _, candidate := range emailPattern.FindAllString(text, -1) {
		if _, err := mail.ParseAddress(candidate); err == nil {
			return true
		}
	}
	for _, candidate := range urlPattern.FindAllString(text, -1) {
		parsed, err := url.Parse(strings.TrimRight(candidate, ".,;!)"))
		if err == nil && parsed.User == nil && strings.Contains(parsed.Hostname(), ".") && !strings.HasPrefix(parsed.Hostname(), ".") {
			return true
		}
	}
	for _, candidate := range phonePattern.FindAllString(text, -1) {
		digits := strings.Map(func(ch rune) rune {
			if unicode.IsDigit(ch) {
				return ch
			}
			return -1
		}, candidate)
		if len(digits) >= 10 && len(digits) <= 15 {
			return true
		}
	}
	return addressPattern.MatchString(text)
}

func clean(input Fields) (Fields, bool) {
	output := emptyFields()
	for key, value := range input {
		if _, exists := output[key]; !exists || strings.ContainsRune(value, 0) || len([]rune(value)) > maximumLength[key] {
			return nil, false
		}
		output[key] = strings.TrimSpace(value)
	}
	return output, true
}

func normalizeMatch(value string) string {
	return strings.Join(strings.Fields(strings.Map(func(ch rune) rune {
		if unicode.IsLetter(ch) || unicode.IsNumber(ch) {
			return unicode.ToLower(ch)
		}
		return ' '
	}, value)), " ")
}

func similarity(left, right string) float64 {
	a := []rune(normalizeMatch(left))
	b := []rune(normalizeMatch(right))
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	if slices.Equal(a, b) {
		return 1
	}
	distances := make([]int, len(b)+1)
	for i := range distances {
		distances[i] = i
	}
	for i, aRune := range a {
		diagonal := distances[0]
		distances[0] = i + 1
		for j, bRune := range b {
			cost := 0
			if aRune != bRune {
				cost = 1
			}
			above := distances[j+1]
			distances[j+1] = min(above+1, distances[j]+1, diagonal+cost)
			diagonal = above
		}
	}
	return 1 - float64(distances[len(b)])/float64(max(len(a), len(b)))
}

func duplicateScore(left, right Fields) int {
	position := similarity(left["position"], right["position"])
	company := similarity(left["company"], right["company"])
	location := similarity(left["location"], right["location"])
	if position < 0.74 || company < 0.80 || location < 0.75 {
		return 0
	}
	score := int(math.Round(100 * (position*0.4 + company*0.4 + location*0.2)))
	if score < 85 {
		return 0
	}
	return score
}
