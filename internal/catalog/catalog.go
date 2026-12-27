// Package catalog holds public reference data (city codes and names). It is a
// constant list like IATA codes, not shared reservation state.
package catalog

type City struct{ Code, Name string }

var Cities = []City{
	{"THR", "تهران"},
	{"MHD", "مشهد"},
	{"SYZ", "شیراز"},
	{"IFN", "اصفهان"},
	{"TBZ", "تبریز"},
	{"KIH", "کیش"},
}

// Name returns the Persian name of a city, or the code when it is unknown.
func Name(code string) string {
	for _, c := range Cities {
		if c.Code == code {
			return c.Name
		}
	}
	return code
}

// DaysAhead is how far into the future the demo inventory reaches.
const DaysAhead = 60
