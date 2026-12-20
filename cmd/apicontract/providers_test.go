package main

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestSharedRouteProviders(t *testing.T) {
	const fixture = `[
 {"path":"api/dyndns/accounts/search_item","methods":["GET"],"repository":"plugins","plugin":"dns/ddclient","controller_path":"dns/ddclient/src/AccountsController.php"},
 {"path":"api/dyndns/accounts/searchItem","methods":["GET"],"repository":"plugins","plugin":"dns/dyndns","controller_path":"dns/dyndns/src/AccountsController.php"},
 {"path":"api/dyndns/accounts","methods":["POST"],"repository":"core","controller_path":"src/OtherController.php"}
 ]`
	ours := []Endpoint{{Name: "accounts", Path: "api/dyndns/accounts/searchItem/1", Method: "GET"}}
	for _, method := range []string{"POST", "GET"} {
		t.Run(method, func(t *testing.T) {
			var rows []UpstreamEndpoint
			if err := json.Unmarshal([]byte(fixture), &rows); err != nil {
				t.Fatal(err)
			}
			rows[1].Methods = []string{method}
			first := Diff(ours, rows, nil)
			slices.Reverse(rows)
			second := Diff(ours, rows, nil)
			if !reflect.DeepEqual(first, second) || RenderMarkdown([]Report{first}) != RenderMarkdown([]Report{second}) {
				t.Fatalf("provider order changed report: %+v vs %+v", first, second)
			}
			if len(first.Errors) != 0 {
				t.Fatal(first.Errors)
			}
			if method == "POST" {
				if len(first.Warnings) != 1 || !strings.Contains(first.Warnings[0].Detail, "dns/dyndns") {
					t.Fatalf("want warning for dyndns alone: %+v", first.Warnings)
				}
			} else if len(first.Warnings) != 0 {
				t.Fatal(first.Warnings)
			}
			md := RenderMarkdown([]Report{first})
			if !strings.Contains(md, "plugins/dns/ddclient/src/AccountsController.php") || !strings.Contains(md, "plugins/dns/dyndns/src/AccountsController.php") || strings.Contains(md, "OtherController") {
				t.Fatalf("missing or extraneous providers: %s", md)
			}
		})
	}
}
