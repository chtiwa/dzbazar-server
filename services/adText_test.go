package services

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/chtiwa/dzbazar-server/models"
)

func TestMentionsPrice(t *testing.T) {
	for _, s := range []string{
		"السعر مناسب", "بسعر خيالي", "2500دج فقط", "2500 د.ج", "والثمن معقول", "توصيل مجاني", "التوصيل باطل",
		"بشحال؟", "تخفيضات الصيف", "خصم 50%", "only 20$", "Prix choc", "ثَمَن", "بالمجان أو مجانًا", "3000 DA",
	} {
		if !MentionsPrice(s) {
			t.Errorf("missed price mention: %q", s)
		}
	}
	for _, s := range []string{
		"عطر يدوم طويلا", "قماش قطني ناعم", "دجاج مشوي", "اطلب الآن", "سعادة كل يوم", "Samsung 25W",
		"شحال من مرة تمنيت", "الداخل واسع", "daily care",
	} {
		if MentionsPrice(s) {
			t.Errorf("false positive: %q", s)
		}
	}
}

// Failed items only are re-requested, Arabic is counted in characters, and the
// retry limit holds.
func TestGenerateAdTextRetriesOnlyFailures(t *testing.T) {
	long := strings.Repeat("ع", 101)
	exact := strings.Repeat("ع", 100) // 200 bytes
	replies := [][]string{{exact, long, "السعر رائع", "نص ثان", "نص ثالث"}, {"نص رابع", long}, {long}, {"never used"}}
	var asked []string
	old := callAdModel
	defer func() { callAdModel = old }()
	callAdModel = func(_, user string) (string, AIUsage, error) {
		asked = append(asked, user)
		b, _ := json.Marshal(map[string][]string{"texts": replies[len(asked)-1]})
		return "```json\n" + string(b) + "\n```", AIUsage{TotalTokens: 1}, nil
	}

	out, usage, err := GenerateAdText(models.Product{Title: "عطر", Description: "<p>يدوم</p>"}, "tiktok", "darija")
	if err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1+adTextRetries || usage.TotalTokens != 3 {
		t.Fatalf("calls = %d, tokens = %d", len(asked), usage.TotalTokens)
	}
	if !strings.Contains(asked[1], `"texts": 2 items`) || !strings.Contains(asked[2], `"texts": 1 items`) {
		t.Errorf("retries asked for the wrong amount: %q / %q", asked[1], asked[2])
	}
	if len(out["texts"]) != 4 {
		t.Fatalf("got %q", out["texts"])
	}
	for _, s := range out["texts"] {
		if utf8.RuneCountInString(s) > 100 || MentionsPrice(s) {
			t.Errorf("invalid item returned: %q", s)
		}
	}
}
