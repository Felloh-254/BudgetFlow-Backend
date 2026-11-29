package constants

var AllowedAccountTypes = map[string]bool{
	"bank":         true,
	"cash":         true,
	"mobile_money": true,
	"investment":   true,
	"loan":         true, // balance is negative: money owed to a lender
}

var AllowedMobileMoneyProviders = map[string]bool{
	"mpesa":        true,
	"airtel_money": true,
}

var AllowedCurrencies = map[string]bool{
	"KES": true,
	"USD": true,
	"EUR": true,
	"GBP": true,
}
