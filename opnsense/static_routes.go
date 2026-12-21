package opnsense

import (
	"net/netip"
	"strings"
)

// RoutesController::searchrouteAction uses searchBase in both 26.1 and
// 26.7. UIModelGrid supplies numeric page metadata and raw Route.xml fields.
type staticRouteResponse struct {
	Current  int  `json:"current"`
	RowCount *int `json:"rowCount"`
	Total    *int `json:"total"`
	Rows     []struct {
		Network string `json:"network"`
		Enabled string `json:"enabled"`
	} `json:"rows"`

	counts map[StaticRouteKey]int
}

// StaticRouteKey groups configured routes without retaining destinations.
type StaticRouteKey struct {
	Proto   string
	Enabled bool
}

// FetchStaticRoutes counts configured routes independently of the kernel table.
// A plain GET defaults to current=1 and rowCount=-1 (all rows) in UIModelGrid.
// Require both counts even for an empty result so a partial page cannot look
// like a configuration change.
func (c *Client) FetchStaticRoutes() (map[StaticRouteKey]int, *APICallError) {
	url, ok := c.endpoints["staticRoutes"]
	if !ok {
		return nil, &APICallError{Endpoint: "staticRoutes", Message: "endpoint not found in client endpoints"}
	}
	var resp staticRouteResponse
	if err := c.do("GET", url, nil, &resp); err != nil {
		return nil, err
	}
	return resp.counts, nil
}

// Validate within the request so rejected HTTP 200 responses reach the result
// observer as failed fetches and cannot enter the response cache.
func (resp *staticRouteResponse) validateResponse() string {
	if resp.Current != 1 || resp.Rows == nil || resp.RowCount == nil || resp.Total == nil ||
		*resp.RowCount != len(resp.Rows) || *resp.Total != len(resp.Rows) {
		return "incomplete static route search"
	}
	counts := make(map[StaticRouteKey]int)
	for _, row := range resp.Rows {
		// NetworkField accepts zero-padded decimal masks. Strip only
		// redundant leading zeros, leaving one digit for an all-zero mask.
		network := row.Network
		if addr, mask, ok := strings.Cut(network, "/"); ok && len(mask) > 1 && mask[0] == '0' {
			for len(mask) > 1 && mask[0] == '0' {
				mask = mask[1:]
			}
			network = addr + "/" + mask
		}
		prefix, err := netip.ParsePrefix(network)
		if err != nil || (row.Enabled != "1" && row.Enabled != "0") {
			return "invalid static route row"
		}
		proto := "ipv4"
		if prefix.Addr().Is6() {
			proto = "ipv6"
		}
		counts[StaticRouteKey{Proto: proto, Enabled: row.Enabled == "1"}]++
	}
	resp.counts = counts
	return ""
}
