package service

import (
	"crypto/rand"
	"math"
	"math/big"
	"strings"

	"budgetapp/internal/models"
)

// NormalizePhone turns Kenyan numbers into 2547XXXXXXXX / 2541XXXXXXXX.
// Masked numbers from M-Pesa ("0712***678") keep their '*' so they can
// still be matched by prefix and suffix. Anything else is returned as digits.
func NormalizePhone(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= '0' && r <= '9') || r == '*' {
			b.WriteRune(r)
		}
	}
	p := b.String()
	switch {
	case strings.HasPrefix(p, "254"):
		return p
	case strings.HasPrefix(p, "0") && len(p) >= 10:
		return "254" + p[1:]
	case (strings.HasPrefix(p, "7") || strings.HasPrefix(p, "1")) && len(p) == 9:
		return "254" + p
	}
	return p
}

// PhonesMatch compares a pledge phone with a payer phone. A masked payer
// phone matches when its visible prefix and suffix both agree.
func PhonesMatch(pledgePhone, payerPhone string) bool {
	a, b := NormalizePhone(pledgePhone), NormalizePhone(payerPhone)
	if a == "" || b == "" || strings.Contains(a, "*") {
		return false
	}
	if !strings.Contains(b, "*") {
		return a == b
	}
	first, last := strings.Index(b, "*"), strings.LastIndex(b, "*")
	prefix, suffix := b[:first], b[last+1:]
	if len(prefix) < 4 || len(suffix) < 3 || len(a) != len(b) {
		return false
	}
	return strings.HasPrefix(a, prefix) && strings.HasSuffix(a, suffix)
}

// MaskPhone hides the middle of a number for display to non-organizers:
// 254712345678 -> 254712***678.
func MaskPhone(p string) string {
	n := NormalizePhone(p)
	if strings.Contains(n, "*") || len(n) < 9 {
		return n
	}
	return n[:6] + "***" + n[len(n)-3:]
}

// matchPledge picks the pledge a contribution belongs to: an exact pledge
// reference typed as the Paybill account number wins; otherwise a unique
// phone match, preferring pledges that still have a balance.
func matchPledge(pledges []models.Pledge, accountRef, phone string) (*models.Pledge, string) {
	ref := strings.ToUpper(strings.TrimSpace(accountRef))
	if ref != "" {
		for i := range pledges {
			if strings.EqualFold(pledges[i].Ref, ref) {
				return &pledges[i], "ref"
			}
		}
	}
	if phone == "" {
		return nil, ""
	}
	var candidates []*models.Pledge
	for i := range pledges {
		if PhonesMatch(pledges[i].Phone, phone) {
			candidates = append(candidates, &pledges[i])
		}
	}
	for _, c := range candidates {
		if c.Paid < c.Amount {
			return c, "phone"
		}
	}
	if len(candidates) > 0 {
		return candidates[0], "phone"
	}
	return nil, ""
}

// pledgeStatus labels how much of a pledge has been paid.
func pledgeStatus(p models.Pledge) string {
	switch {
	case p.Paid >= p.Amount-0.005:
		return "paid"
	case p.Paid > 0:
		return "partial"
	}
	return "unpaid"
}

// computeStats builds the accountability summary from the detail lists.
func computeStats(f *models.Fundraiser, balance float64, pledges []models.Pledge, contribs []models.Contribution, expenses []models.FundExpense) *models.FundStats {
	s := &models.FundStats{Balance: round2(balance), Contributions: len(contribs)}
	who := map[string]bool{}
	for _, c := range contribs {
		s.Raised += c.Amount
		if c.PledgeID == nil {
			s.Unmatched++
		}
		key := NormalizePhone(c.Phone)
		if key == "" {
			key = strings.ToUpper(strings.TrimSpace(c.ContributorName))
		}
		if key == "" {
			key = c.MpesaCode
		}
		who[key] = true
	}
	s.Contributors = len(who)
	for _, e := range expenses {
		s.Spent += e.Amount + e.Fee
	}
	for _, p := range pledges {
		s.Pledged += p.Amount
		s.PledgedPaid += math.Min(p.Paid, p.Amount)
		if rem := p.Amount - p.Paid; rem > 0 {
			s.Outstanding += rem
		}
		switch pledgeStatus(p) {
		case "paid":
			s.PledgesFull++
		case "partial":
			s.PledgesPartial++
		default:
			s.PledgesUnpaid++
		}
	}
	s.Raised, s.Spent, s.Pledged = round2(s.Raised), round2(s.Spent), round2(s.Pledged)
	s.PledgedPaid, s.Outstanding = round2(s.PledgedPaid), round2(s.Outstanding)
	if f.TargetAmount > 0 {
		s.PercentOfTarget = math.Round(s.Raised/f.TargetAmount*1000) / 10
	}
	return s
}

// randomCode returns n characters from an alphabet without look-alikes
// (no 0/O, 1/I/L), easy to read out and type as an account number.
func randomCode(n int, alphabet string) string {
	b := make([]byte, n)
	max := big.NewInt(int64(len(alphabet)))
	for i := range b {
		v, err := rand.Int(rand.Reader, max)
		if err != nil {
			panic(err) // crypto/rand failing is unrecoverable
		}
		b[i] = alphabet[v.Int64()]
	}
	return string(b)
}

const (
	codeAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"
	slugAlphabet = "abcdefghijkmnpqrstuvwxyz23456789"
)
