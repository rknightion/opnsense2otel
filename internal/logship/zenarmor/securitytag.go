package zenarmor

import "encoding/json"

// securityTags decodes the security_tags array without ever failing. The field is
// decoration on the record, and a decode error here would cost the whole document its
// attributes, action and exclusion rules. A bare string counts as one tag; empty and
// non-string elements are skipped, and any other shape means no tags.
type securityTags []string

func (s *securityTags) UnmarshalJSON(b []byte) error {
	*s = nil
	var v any
	if json.Unmarshal(b, &v) != nil {
		return nil
	}
	elems, isList := v.([]any)
	if !isList {
		elems = []any{v}
	}
	for _, e := range elems {
		if tag, isString := e.(string); isString && tag != "" {
			*s = append(*s, tag)
		}
	}
	return nil
}

// zenSecurityTags is the closed security-tag vocabulary, in the same explicit-map
// shape as zenDeviceCategories and for the same reason: the value becomes a Loki INDEX
// LABEL (logship.AttrSecurityTag), and it arrives over a push receiver, so unclamped a
// sender could mint one permanent stream per invented tag.
//
// The list is Zenarmor 2.7.5's own category table (settings.db web_categories, the rows
// with is_security_category=1), so a rare tag such as Phishing is selectable the first
// time it fires. Three entries are not flagged in that table:
//
//   - "Dead Sites" was observed in security_tags on a live box.
//   - "Proxy" and "DNS over HTTPS" are the plain spellings of the table's "Proxys" and
//     "DNS over HTTPSS", which look like suffixes added to keep its names unique. Both
//     spellings are listed because neither has been observed on the wire.
//
// Adding a value here widens a resource-key dimension, so it means re-checking
// maxLogResources against observedResourceCombos in the sink.
var zenSecurityTags = map[string]string{
	"Botnet C&C":                "Botnet C&C",
	"Botnet DGA Domains":        "Botnet DGA Domains",
	"Compromised Website":       "Compromised Website",
	"DNS Tunneling":             "DNS Tunneling",
	"DNS over HTTPS":            "DNS over HTTPS",
	"DNS over HTTPSS":           "DNS over HTTPSS",
	"Dead Sites":                "Dead Sites",
	"Dynamic DNS Sites":         "Dynamic DNS Sites",
	"Firstly Seen Sites":        "Firstly Seen Sites",
	"Hacking":                   "Hacking",
	"Keyloggers and Monitoring": "Keyloggers and Monitoring",
	"Malformed DNS Packet":      "Malformed DNS Packet",
	"Malware/Virus":             "Malware/Virus",
	"Newly Recovered Sites":     "Newly Recovered Sites",
	"Newly Registered Sites":    "Newly Registered Sites",
	"Parked Domains":            "Parked Domains",
	"Phishing":                  "Phishing",
	"Potentially Dangerous":     "Potentially Dangerous",
	"Proxy":                     "Proxy",
	"Proxys":                    "Proxys",
	"Recent Malware/Phishing/Virus Outbreaks": "Recent Malware/Phishing/Virus Outbreaks",
	"Spam sites":               "Spam sites",
	"Spyware and Adware":       "Spyware and Adware",
	"Undecided Not Safe Sites": "Undecided Not Safe Sites",
	"Undecided Safe Sites":     "Undecided Safe Sites",
}

// clampSecurityTag folds a security tag to the label vocabulary. Empty stays empty: an
// untagged record (over 99.9% of connections) must carry no label at all.
func clampSecurityTag(v string) string {
	if v == "" {
		return ""
	}
	if mapped, ok := zenSecurityTags[v]; ok {
		return mapped
	}
	return zenOther
}
