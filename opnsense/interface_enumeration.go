package opnsense

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/rknightion/opnsense2otel/v5/internal/fetchshare"
)

// interfaceConfigEntry is one device's entry in
// api/diagnostics/interface/get_interface_config. The endpoint serves a
// top-level JSON object keyed by device name, so this is the value type, not
// the response type.
//
// It exists for the schema registry and the live-box canary only: the
// ordered walk decodes just the IPv6 block, so a change in another
// field cannot break the device count. The field set mirrors
// legacy_interfaces_details() in OPNsense core's src/etc/inc/interfaces.lib.inc,
// before interfaces_info projects away the IPv6 flags.
type interfaceConfigEntry struct {
	Device string `json:"device"`

	Flags        []string `json:"flags"`
	Capabilities []string `json:"capabilities"`
	Options      []string `json:"options"`

	// ND6 is the nd6 options block, and it is an OBJECT wrapping the flag list,
	// not the bare list this originally modelled: legacy_interfaces_details()
	// builds it as ["flags" => explode(",", ...)] — identical on master,
	// stable/26.7, stable/26.1 and stable/25.7, so no release has ever served
	// the flat shape (#371). Absent entirely on rows ifconfig prints no "nd6
	// options=" line for (pflog0, pfsync0).
	ND6 interfaceND6 `json:"nd6"`

	MACAddr   string `json:"macaddr"`
	MACAddrHW string `json:"macaddr_hw"`

	// Raw addresses carry the prefix length separately from ipaddr.
	IPv4 []interfaceAddressRaw  `json:"ipv4"`
	IPv6 []interfaceIPv6Address `json:"ipv6"`

	SupportedMedia []string `json:"supported_media"`
	Media          string   `json:"media"`
	MediaRaw       string   `json:"media_raw"`
	Status         string   `json:"status"`
	IsPhysical     bool     `json:"is_physical"`

	// MTU is json.Number rather than string: 26.7 retyped a batch of counters
	// from quoted strings to bare JSON numbers, and json.Number decodes both,
	// so the canary accepts either shape instead of reporting a representation
	// change as drift.
	MTU json.Number `json:"mtu"`

	// SFP is the transceiver block, a plain string map because OPNsense emits
	// dynamic per-lane DOM keys ("lane_1_rx_power", ...) alongside the fixed
	// identity keys; flexStringMap additionally tolerates the PHP-side empty
	// map serialized as [].
	SFP flexStringMap `json:"sfp"`
}

// interfaceND6 is one device's nd6(4) options, as ifconfig prints them and
// legacy_interfaces_details() wraps them.
type interfaceND6 struct {
	Flags []string `json:"flags"`
}

// interfaceConfigResponse is the top-level shape of get_interface_config: an
// object keyed by device name. It describes SHAPE for the schema registry and
// the live canary. It is NOT how the fetch decodes the payload — a Go map
// cannot carry key order, which FetchInterfaceEnumeration preserves.
type interfaceConfigResponse map[string]interfaceConfigEntry

// Both supported releases initialise each flag to false in
// legacy_interfaces_details(). Pointers distinguish that from missing data.
type interfaceIPv6Address struct {
	IPAddr     string `json:"ipaddr"`
	Tentative  *bool  `json:"tentative"`
	Detached   *bool  `json:"detached"`
	Deprecated *bool  `json:"deprecated"`
}

// FetchInterfaceEnumeration returns device names in wire (attach) order.
// NetFlow uses the count as a cross-check and ranks kernel indexes separately.
func (c *Client) FetchInterfaceEnumeration() ([]string, *APICallError) {
	return c.fetchInterfaceConfig(nil)
}

// FetchInterfaceIPv6States returns counts by device and flag, including
// link-local addresses. A flag is absent if any address lacks that reading.
// Only the ordered device names are shared with the flow refresher.
func (c *Client) FetchInterfaceIPv6States() (map[string]map[string]int, *APICallError) {
	states := make(map[string]map[string]int)
	devices, err := c.fetchInterfaceConfig(states)
	if err != nil {
		return nil, err
	}
	c.publishResult(fetchshare.KeyInterfaceConfig, devices)
	return states, nil
}

func (c *Client) fetchInterfaceConfig(states map[string]map[string]int) ([]string, *APICallError) {
	url, ok := c.endpoints["interfaceConfig"]
	if !ok {
		return nil, &APICallError{
			Endpoint:   "interfaceConfig",
			Message:    "endpoint not found in client endpoints",
			StatusCode: 0,
		}
	}

	var raw json.RawMessage
	if err := c.do("GET", url, nil, &raw); err != nil {
		return nil, err
	}

	devices, perr := parseInterfaceEnumeration(raw, states)
	if perr != nil {
		return nil, &APICallError{
			Endpoint:   string(url),
			Message:    "failed to parse interface config: " + decodeFailureReason(perr),
			StatusCode: 0,
		}
	}
	return devices, nil
}

// parseInterfaceEnumeration walks a get_interface_config body and returns its
// top-level keys in wire order.
//
// Every failure mode here returns an error instead of a partial list on
// purpose. A short or reordered enumeration does not look broken downstream —
// it looks like a perfectly plausible device list that labels flow records with
// the wrong interface. An absent enumeration is recoverable (the collector
// emits nothing); a confidently wrong one is not.
func parseInterfaceEnumeration(raw json.RawMessage, states map[string]map[string]int) ([]string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))

	tok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("failed to read interface config body: %w", err)
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, fmt.Errorf("interface config body is not a JSON object (got %v)", tok)
	}

	var devices []string
	seen := make(map[string]struct{})

	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("failed to read interface config key: %w", err)
		}
		key, ok := keyTok.(string)
		if !ok {
			// Unreachable for well-formed JSON (object keys are always
			// strings); guarded rather than type-asserted so a decoder change
			// can never panic a scrape.
			return nil, fmt.Errorf("interface config key is not a string (got %v)", keyTok)
		}

		// Preserve every slot even if its value is null or changes shape.
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, fmt.Errorf("failed to read interface config value for %q: %w", key, err)
		}

		// A zero-length key cannot be a real device: ifinfo prints a name for
		// every line it emits. Giving it a slot would insert a phantom index
		// and shift every real device after it, which is the exact failure this
		// endpoint was adopted to fix — so drop it rather than count it.
		if key == "" {
			continue
		}

		// A repeated key means the list no longer maps 1:1 onto ifinfo
		// positions. Counting the device twice would silently shift everything
		// after it, and picking one occurrence would be a guess about which
		// slot is real, so report instead.
		if _, dup := seen[key]; dup {
			return nil, fmt.Errorf("duplicate device %q in interface config: enumeration cannot be trusted", key)
		}
		seen[key] = struct{}{}
		devices = append(devices, key)
		if states != nil {
			if counts := ipv6StateCounts(value); len(counts) > 0 {
				states[key] = counts
			}
		}
	}

	// Consume the closing brace so a truncated body (which leaves the stream
	// mid-object) is reported rather than silently yielding a short list.
	if _, err := dec.Token(); err != nil {
		return nil, fmt.Errorf("failed to read end of interface config body: %w", err)
	}

	return devices, nil
}

// Decode only the IPv6 block. A malformed device must not discard its
// neighbours or change the independent device count used by NetFlow.
func ipv6StateCounts(value json.RawMessage) map[string]int {
	var row struct {
		IPv6 []interfaceIPv6Address `json:"ipv6"`
	}
	if err := json.Unmarshal(value, &row); err != nil || len(row.IPv6) == 0 {
		return nil
	}
	counts := map[string]int{"tentative": 0, "detached": 0, "deprecated": 0}
	for _, addr := range row.IPv6 {
		if addr.IPAddr == "" {
			return nil
		}
		for state, flag := range map[string]*bool{
			"tentative": addr.Tentative, "detached": addr.Detached, "deprecated": addr.Deprecated,
		} {
			if flag == nil {
				delete(counts, state)
			} else if _, known := counts[state]; known && *flag {
				counts[state]++
			}
		}
	}
	return counts
}
