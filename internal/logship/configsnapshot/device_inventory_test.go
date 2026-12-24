package configsnapshot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"reflect"
	"testing"

	"github.com/rknightion/opnsense2otel/v6/opnsense"
)

// These are normalized values returned by the current opnsense package models,
// not invented wire payloads. Hostdiscovery and LLDP rows exercise the bounded
// non-metric projections retained alongside their aggregate/metric views.
func TestFuseDeviceInventoryMergesAllIdentityFields(t *testing.T) {
	observations := []DeviceInventoryObservation{
		{
			Source: "dhcpv4", MAC: "AA-BB-CC-DD-EE-01", IP: "192.0.2.10",
			Hostname: "dhcp-name", Interface: "LAN", Vendor: "DHCP vendor",
			FirstSeen: "2026-09-01T10:00:00+01:00",
		},
		{
			Source: "arp", MAC: "aa:bb:cc:dd:ee:01", IP: "192.0.2.10",
			Hostname: "arp-name", Interface: "ix0", Vendor: "ARP vendor",
			LastSeen: "2026-09-01T12:00:00Z",
		},
		{
			Source: "ndp", MAC: "AA:BB:CC:DD:EE:01", IP: "2001:db8::10%ix0",
			Interface: "LAN", Vendor: "NDP vendor",
		},
		{
			Source: "hostdiscovery", MAC: "aa:bb:cc:dd:ee:01", IP: "192.0.2.10",
			FirstSeen: "2026-08-31T23:00:00Z",
			LastSeen:  "2026-09-01T13:00:00Z",
		},
		{
			Source: "dhcpv6", IP: "2001:db8::11", Interface: "LAN",
		},
		{
			Source: "arp", MAC: "aa:bb:cc:dd:ee:01", IP: "2001:db8::11",
		},
		// LLDP observations can use a chassis identity without a host MAC.
		{
			Source: "lldp", Identity: "lldp:name:core-switch", Hostname: "Core-Switch", Interface: "ix0",
		},
		{
			Source: "lldp", Identity: "LLDP:NAME:CORE-SWITCH", Hostname: "core-switch", Interface: "ix1",
		},
	}

	got := fuseDeviceInventory(observations)
	if len(got) != 2 {
		t.Fatalf("fuseDeviceInventory returned %d devices, want 2: %+v", len(got), got)
	}

	var host, neighbor *fusedDevice
	for i := range got {
		switch got[i].ID {
		case "mac:aa:bb:cc:dd:ee:01":
			host = &got[i]
		case "identity:lldp:name:core-switch":
			neighbor = &got[i]
		}
	}
	if host == nil || neighbor == nil {
		t.Fatalf("fused IDs = %v, want MAC and LLDP identities", []string{got[0].ID, got[1].ID})
	}

	wantHost := DeviceInventoryRecord{
		MAC:       "aa:bb:cc:dd:ee:01",
		IPs:       []string{"192.0.2.10", "2001:db8::10", "2001:db8::11"},
		Hostname:  "arp-name", // live ARP wins over DHCP at the stated priority
		Interface: "LAN",      // stable lexical choice among the observed names
		FirstSeen: "2026-08-31T23:00:00Z",
		LastSeen:  "2026-09-01T13:00:00Z",
		Vendor:    "ARP vendor", // ARP/NDP OUI data wins over DHCP metadata
	}
	if !reflect.DeepEqual(host.Record, wantHost) {
		t.Errorf("fused host = %+v, want %+v", host.Record, wantHost)
	}

	wantNeighbor := DeviceInventoryRecord{
		IPs:       []string{},
		Hostname:  "Core-Switch",
		Interface: "ix0",
	}
	if !reflect.DeepEqual(neighbor.Record, wantNeighbor) {
		t.Errorf("fused LLDP neighbor = %+v, want %+v", neighbor.Record, wantNeighbor)
	}
}

func TestFuseDeviceInventoryDoesNotCollapseConflictingMACsOnOneIP(t *testing.T) {
	got := fuseDeviceInventory([]DeviceInventoryObservation{
		{Source: "arp", MAC: "aa:bb:cc:dd:ee:01", IP: "192.0.2.50"},
		{Source: "ndp", MAC: "aa:bb:cc:dd:ee:02", IP: "192.0.2.50"},
		// With two MAC-bearing candidates, an IP-only row is ambiguous and is
		// retained as its own identity rather than assigned to either device.
		{Source: "dhcpv6", IP: "192.0.2.50"},
	})
	if len(got) != 3 {
		t.Fatalf("fuseDeviceInventory returned %d devices, want 3 for conflicting MACs: %+v", len(got), got)
	}
}

func TestFuseDeviceInventoryDoesNotCollapseConflictingMACsOnOneIdentity(t *testing.T) {
	got := fuseDeviceInventory([]DeviceInventoryObservation{
		{Source: "lldp", Identity: "chassis:shared-name", MAC: "aa:bb:cc:dd:ee:01"},
		{Source: "lldp", Identity: "chassis:shared-name", MAC: "aa:bb:cc:dd:ee:02"},
	})
	if len(got) != 2 {
		t.Fatalf("fuseDeviceInventory returned %d devices, want 2 for conflicting identity MACs: %+v", len(got), got)
	}
}

type fakeDeviceInventoryFetcher struct {
	observations []DeviceInventoryObservation
	err          error
}

func (f *fakeDeviceInventoryFetcher) FetchDeviceInventory(ctx context.Context) ([]DeviceInventoryObservation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return f.observations, f.err
}

func TestDeviceInventoryProviderMarksOnlyFirstObservationAsNew(t *testing.T) {
	fetcher := &fakeDeviceInventoryFetcher{observations: []DeviceInventoryObservation{{
		Source: "arp", MAC: "aa:bb:cc:dd:ee:01", IP: "192.0.2.10",
	}}}
	provider := newDeviceInventoryProviderWithFetcher(fetcher)

	first, err := provider.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("first Snapshot: %v", err)
	}
	provider.CommitSnapshot()
	second, err := provider.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("second Snapshot: %v", err)
	}
	if len(first) != 1 || len(second) != 1 {
		t.Fatalf("snapshot sizes = %d and %d, want one entity each", len(first), len(second))
	}
	firstRecord := first[0].Value.(DeviceInventoryRecord)
	secondRecord := second[0].Value.(DeviceInventoryRecord)
	if !firstRecord.NewDevice {
		t.Error("first observation did not carry new_device=true")
	}
	if secondRecord.NewDevice {
		t.Error("unchanged known observation carried new_device=true")
	}
}

func TestDeviceInventoryProviderDoesNotAdvanceSeenAfterFailure(t *testing.T) {
	fetcher := &fakeDeviceInventoryFetcher{err: errors.New("firewall unavailable")}
	provider := newDeviceInventoryProviderWithFetcher(fetcher)
	if _, err := provider.Snapshot(context.Background()); err == nil {
		t.Fatal("Snapshot succeeded despite fetcher failure")
	}

	fetcher.err = nil
	fetcher.observations = []DeviceInventoryObservation{{Source: "arp", MAC: "aa:bb:cc:dd:ee:01", IP: "192.0.2.10"}}
	entities, err := provider.Snapshot(context.Background())
	if err != nil {
		t.Fatalf("successful Snapshot after failure: %v", err)
	}
	if len(entities) != 1 || !entities[0].Value.(DeviceInventoryRecord).NewDevice {
		t.Fatalf("post-failure snapshot = %+v, want one new device", entities)
	}
}

func TestDeviceInventoryProviderHonorsCancellation(t *testing.T) {
	fetcher := &fakeDeviceInventoryFetcher{observations: []DeviceInventoryObservation{{
		Source: "arp", MAC: "aa:bb:cc:dd:ee:01", IP: "192.0.2.10",
	}}}
	provider := newDeviceInventoryProviderWithFetcher(fetcher)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := provider.Snapshot(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Snapshot error = %v, want context.Canceled", err)
	}
}

type fakeDeviceInventoryAPI struct {
	arp      opnsense.ArpTable
	arpErr   *opnsense.APICallError
	ndp      opnsense.NDPTable
	ndpErr   *opnsense.APICallError
	kea4     opnsense.KeaLeases
	kea4Err  *opnsense.APICallError
	kea6     opnsense.KeaLeases
	kea6Err  *opnsense.APICallError
	dnsmasq  opnsense.DnsmasqLeases
	dnsErr   *opnsense.APICallError
	dhcp4    opnsense.DHCPv4Leases
	dhcp4Err *opnsense.APICallError
	dhcp6    opnsense.DHCPv6Leases
	dhcp6Err *opnsense.APICallError
	host     opnsense.HostDiscoveryInventory
	hostErr  *opnsense.APICallError
	lldp     opnsense.LLDPNeighbors
	lldpErr  *opnsense.APICallError
}

func (f *fakeDeviceInventoryAPI) FetchArpTable() (opnsense.ArpTable, *opnsense.APICallError) {
	return f.arp, f.arpErr
}
func (f *fakeDeviceInventoryAPI) FetchNDPTable() (opnsense.NDPTable, *opnsense.APICallError) {
	return f.ndp, f.ndpErr
}
func (f *fakeDeviceInventoryAPI) FetchKeaLeases4() (opnsense.KeaLeases, *opnsense.APICallError) {
	return f.kea4, f.kea4Err
}
func (f *fakeDeviceInventoryAPI) FetchKeaLeases6() (opnsense.KeaLeases, *opnsense.APICallError) {
	return f.kea6, f.kea6Err
}
func (f *fakeDeviceInventoryAPI) FetchDnsmasqLeases() (opnsense.DnsmasqLeases, *opnsense.APICallError) {
	return f.dnsmasq, f.dnsErr
}
func (f *fakeDeviceInventoryAPI) FetchDHCPv4Leases() (opnsense.DHCPv4Leases, *opnsense.APICallError) {
	return f.dhcp4, f.dhcp4Err
}
func (f *fakeDeviceInventoryAPI) FetchDHCPv6Leases() (opnsense.DHCPv6Leases, *opnsense.APICallError) {
	return f.dhcp6, f.dhcp6Err
}
func (f *fakeDeviceInventoryAPI) FetchHostDiscovery() (opnsense.HostDiscoveryInventory, *opnsense.APICallError) {
	return f.host, f.hostErr
}
func (f *fakeDeviceInventoryAPI) FetchLLDPNeighbors() (opnsense.LLDPNeighbors, *opnsense.APICallError) {
	return f.lldp, f.lldpErr
}

func TestCollectDeviceInventoryMapsCurrentNormalizedSources(t *testing.T) {
	api := &fakeDeviceInventoryAPI{
		arp: opnsense.ArpTable{Arp: []opnsense.Arp{{
			Mac: "aa:bb:cc:dd:ee:01", IP: "192.0.2.10", Hostname: "arp-name",
			Device: "ix0", IntfDescription: "LAN", Manufacturer: "ARP vendor",
		}}},
		ndp: opnsense.NDPTable{Entries: []opnsense.NDPEntry{{
			Mac: "aa:bb:cc:dd:ee:01", IP: "2001:db8::10", Device: "ix0",
			IntfDescription: "LAN", Manufacturer: "ARP vendor",
		}}},
		kea4: opnsense.KeaLeases{Leases: []opnsense.KeaLease{{
			HWAddr: "aa:bb:cc:dd:ee:01", Address: "192.0.2.10", Hostname: "kea-name",
			IfDescr: "LAN", Vendor: "Kea vendor",
		}}},
		kea6: opnsense.KeaLeases{},
		dnsmasq: opnsense.DnsmasqLeases{Leases: []opnsense.DnsmasqLease{{
			HWAddr: "aa:bb:cc:dd:ee:01", Address: "192.0.2.10", Hostname: "dnsmasq-name",
			IfDescr: "LAN", Vendor: "dnsmasq vendor",
		}}},
		dhcp4: opnsense.DHCPv4Leases{Present: true, Leases: []opnsense.DHCPv4Lease{{
			MAC: "aa:bb:cc:dd:ee:01", Address: "192.0.2.10", Hostname: "isc4-name", IfDescr: "LAN",
		}}},
		dhcp6: opnsense.DHCPv6Leases{Leases: []opnsense.DHCPv6Lease{{
			MAC: "aa:bb:cc:dd:ee:01", Address: "2001:db8::10", IfDescr: "LAN",
		}}},
		host: opnsense.HostDiscoveryInventory{
			Groups: []opnsense.HostDiscoveryGroup{{
				Interface: "LAN", Source: "discovery", Manufacturer: "ARP vendor", Hosts: 1,
			}},
			Hosts: []opnsense.HostDiscoveryHost{{
				Source: "discovery", Interface: "LAN", MAC: "aa:bb:cc:dd:ee:01",
				IP: "192.0.2.10", Vendor: "ARP vendor",
				FirstSeen: "2026-08-31T23:00:00Z", LastSeen: "2026-09-01T13:00:00Z",
			}},
		},
		lldp: opnsense.LLDPNeighbors{Present: true, Neighbors: []opnsense.LLDPNeighbor{{
			Interface: "ix0", ChassisName: "core-switch", ChassisMAC: "aa:bb:cc:dd:ee:02",
			MgmtIPs: []string{"192.0.2.20"}, PortID: "local Port 1",
		}}},
	}

	observations, err := collectDeviceInventory(api)
	if err != nil {
		t.Fatalf("collectDeviceInventory: %v", err)
	}
	counts := make(map[string]int)
	for _, observation := range observations {
		counts[observation.Source]++
	}
	for _, source := range []string{"arp", "ndp", "kea4", "kea6", "dnsmasq", "dhcpv4", "dhcpv6", "hostdiscovery", "lldp"} {
		if counts[source] == 0 && source != "kea6" {
			t.Errorf("source %q produced no observation; counts=%v", source, counts)
		}
	}
	var lldpObservation DeviceInventoryObservation
	for _, observation := range observations {
		if observation.Source == "lldp" {
			lldpObservation = observation
		}
	}
	if lldpObservation.Identity != "lldp:mac:aa:bb:cc:dd:ee:02" ||
		lldpObservation.MAC != "aa:bb:cc:dd:ee:02" ||
		lldpObservation.IP != "192.0.2.20" ||
		lldpObservation.Hostname != "core-switch" {
		t.Errorf("LLDP observation = %+v, want stable chassis identity", lldpObservation)
	}
}

func TestCollectDeviceInventoryToleratesOptionalBackend404s(t *testing.T) {
	api := &fakeDeviceInventoryAPI{
		kea4Err:  &opnsense.APICallError{Endpoint: "keaLeases4", StatusCode: http.StatusNotFound},
		kea6Err:  &opnsense.APICallError{Endpoint: "keaLeases6", StatusCode: http.StatusNotFound},
		dnsErr:   &opnsense.APICallError{Endpoint: "dnsmasqLeases", StatusCode: http.StatusNotFound},
		dhcp4Err: &opnsense.APICallError{Endpoint: "dhcpv4", StatusCode: http.StatusNotFound},
		dhcp6Err: &opnsense.APICallError{Endpoint: "dhcpv6", StatusCode: http.StatusNotFound},
		arp:      opnsense.ArpTable{Arp: []opnsense.Arp{{Mac: "aa:bb:cc:dd:ee:01", IP: "192.0.2.10"}}},
	}
	if _, err := collectDeviceInventory(api); err != nil {
		t.Fatalf("collectDeviceInventory returned an optional 404: %v", err)
	}
}

func TestCollectDeviceInventoryPropagatesCoreFailure(t *testing.T) {
	api := &fakeDeviceInventoryAPI{
		arpErr: &opnsense.APICallError{Endpoint: "arp", StatusCode: http.StatusInternalServerError},
	}
	if _, err := collectDeviceInventory(api); err == nil {
		t.Fatal("collectDeviceInventory swallowed core ARP failure")
	}
}

func rebuildDeviceBuilderMapsFromScratch(devices []*fusedDevice) (map[string]int, map[string]map[int]struct{}, map[string]int) {
	mac := make(map[string]int)
	ip := make(map[string]map[int]struct{})
	identity := make(map[string]int)
	for index, device := range devices {
		if device == nil {
			continue
		}
		if device.mac != "" {
			mac[device.mac] = index
		}
		for addr := range device.ips {
			if ip[addr] == nil {
				ip[addr] = make(map[int]struct{})
			}
			ip[addr][index] = struct{}{}
		}
		for id := range device.identities {
			identity[id] = index
		}
	}
	return mac, ip, identity
}

func seededFusionTestObservations() []DeviceInventoryObservation {
	// Start with targeted edge-case sequences covering shared identities across
	// slots where a MAC-less slot merges with a higher-slot MAC device while an
	// intermediate slot also holds the same identity, plus MAC-less IP upgrades
	// and conflicting MACs.
	obs := []DeviceInventoryObservation{
		{Source: "dhcpv4", IP: "192.0.2.10", Hostname: "macless-first", Interface: "LAN"},
		{Source: "lldp", Identity: "lldp:name:shared-core", MAC: "02:00:00:00:00:01", Hostname: "core-a", Interface: "ix0"},
		{Source: "lldp", Identity: "lldp:name:shared-core", MAC: "02:00:00:00:00:02", Hostname: "core-b", Interface: "ix1"},
		{Source: "arp", MAC: "02:00:00:00:00:02", IP: "192.0.2.10", Hostname: "core-b-arp", Interface: "LAN"},
		// Upgrade via identity, then merge two MAC-less IP records into a MAC device.
		{Source: "dhcpv6", IP: "2001:db8::10", Interface: "LAN"},
		{Source: "lldp", Identity: "lldp:name:edge-macless", Hostname: "edge-macless", Interface: "ix2"},
		{Source: "arp", MAC: "02:00:00:00:00:03", IP: "2001:db8::10", Identity: "lldp:name:edge-macless", Interface: "LAN"},
	}

	rng := rand.New(rand.NewPCG(0x1532a101, 0x1532b202))
	sources := []string{"arp", "ndp", "kea4", "kea6", "dnsmasq", "dhcpv4", "dhcpv6", "hostdiscovery", "lldp"}
	sharedIPs := []string{
		"192.0.2.20", "192.0.2.21", "198.51.100.10", "198.51.100.11",
		"203.0.113.10", "2001:db8::20", "2001:db8::21", "2001:db8::22",
	}
	sharedIdentities := []string{
		"lldp:name:shared-sw-0", "lldp:name:shared-sw-1",
		"lldp:name:shared-sw-2", "lldp:name:shared-sw-3",
	}
	ifaces := []string{"LAN", "OPT1", "ix0", "ix1", "unknown"}

	for step := range 400 {
		source := sources[rng.IntN(len(sources))]
		var mac string
		switch rng.IntN(10) {
		case 0, 1, 2:
			// MAC-less observation to exercise IP/identity upgrades and merges.
			mac = ""
		default:
			macIdx := rng.IntN(60)
			mac = fmt.Sprintf("02:00:00:00:%02x:%02x", macIdx>>8, macIdx&0xff)
		}

		var ip string
		switch rng.IntN(10) {
		case 0, 1, 2:
			ip = sharedIPs[rng.IntN(len(sharedIPs))]
		case 3:
			ip = ""
		default:
			host := rng.IntN(80) + 1
			if rng.IntN(3) == 0 {
				ip = fmt.Sprintf("2001:db8::%x", host)
			} else {
				ip = fmt.Sprintf("10.10.%d.%d", host/250, 1+host%250)
			}
		}

		var identity string
		if source == "lldp" || rng.IntN(5) == 0 {
			if rng.IntN(2) == 0 {
				identity = sharedIdentities[rng.IntN(len(sharedIdentities))]
			} else {
				identity = fmt.Sprintf("lldp:name:node-%02d", rng.IntN(24))
			}
		}

		var firstSeen, lastSeen string
		if source == "hostdiscovery" || rng.IntN(6) == 0 {
			firstSeen = fmt.Sprintf("2026-09-01T00:%02d:%02dZ", rng.IntN(60), rng.IntN(60))
			lastSeen = fmt.Sprintf("2026-09-02T%02d:%02d:00Z", rng.IntN(24), rng.IntN(60))
		}

		obs = append(obs, DeviceInventoryObservation{
			Source:    source,
			Identity:  identity,
			MAC:       mac,
			IP:        ip,
			Hostname:  fmt.Sprintf("host-%03d", rng.IntN(70)),
			Interface: ifaces[rng.IntN(len(ifaces))],
			FirstSeen: firstSeen,
			LastSeen:  lastSeen,
			Vendor:    fmt.Sprintf("vendor-%02d", rng.IntN(12)),
		})
		_ = step
	}
	return obs
}

func TestDeviceBuilderIncrementalMapsMatchFromScratch(t *testing.T) {
	observations := seededFusionTestObservations()
	builder := newDeviceBuilder()
	for i, raw := range observations {
		normalized, ok := normalizeObservation(raw)
		if !ok {
			continue
		}
		builder.add(normalized)
		wantMAC, wantIP, wantIdentity := rebuildDeviceBuilderMapsFromScratch(builder.devices)
		if !reflect.DeepEqual(builder.mac, wantMAC) {
			t.Fatalf("step %d: mac map mismatch:\ngot:  %v\nwant: %v", i, builder.mac, wantMAC)
		}
		if !reflect.DeepEqual(builder.ip, wantIP) {
			t.Fatalf("step %d: ip map mismatch:\ngot:  %v\nwant: %v", i, builder.ip, wantIP)
		}
		if !reflect.DeepEqual(builder.identity, wantIdentity) {
			t.Fatalf("step %d: identity map mismatch:\ngot:  %v\nwant: %v", i, builder.identity, wantIdentity)
		}
	}
}

func TestFuseDeviceInventorySeededGoldenHash(t *testing.T) {
	const wantGoldenHash = "d28a093a0037601e1938a2f883cec5d0ad45fb3951cf1d680746eb4dc4a720a6"
	fused := fuseDeviceInventory(seededFusionTestObservations())
	encoded, err := json.Marshal(fused)
	if err != nil {
		t.Fatalf("json.Marshal(fused): %v", err)
	}
	sum := sha256.Sum256(encoded)
	gotHash := hex.EncodeToString(sum[:])
	if gotHash != wantGoldenHash {
		t.Fatalf("golden hash = %s, want %s (devices=%d)", gotHash, wantGoldenHash, len(fused))
	}
}

func syntheticFusionObservations(deviceCount int) []DeviceInventoryObservation {
	obs := make([]DeviceInventoryObservation, 0, deviceCount*4)
	for i := range deviceCount {
		mac := fmt.Sprintf("02:00:00:%02x:%02x:%02x", (i>>16)&0xff, (i>>8)&0xff, i&0xff)
		ip4 := fmt.Sprintf("10.%d.%d.%d", 1+(i>>16)&0xff, (i>>8)&0xff, 1+(i%250))
		ip6 := fmt.Sprintf("2001:db8:%x::%x", (i>>8)+1, (i&0xff)+1)
		hostname := fmt.Sprintf("device-%04d", i)
		obs = append(obs,
			DeviceInventoryObservation{
				Source:    "arp",
				MAC:       mac,
				IP:        ip4,
				Hostname:  hostname,
				Interface: "LAN",
				Vendor:    "vendor-a",
			},
			DeviceInventoryObservation{
				Source:    "ndp",
				MAC:       mac,
				IP:        ip6,
				Interface: "LAN",
			},
			DeviceInventoryObservation{
				Source:    "kea4",
				MAC:       mac,
				IP:        ip4,
				Hostname:  hostname,
				Interface: "LAN",
			},
			DeviceInventoryObservation{
				Source:    "hostdiscovery",
				MAC:       mac,
				IP:        ip4,
				Interface: "LAN",
				FirstSeen: "2026-09-01T00:00:00Z",
				LastSeen:  "2026-09-02T00:00:00Z",
			},
		)
	}
	return obs
}

func TestFuseDeviceInventoryAllocsPerRunScaling(t *testing.T) {
	obs50 := syntheticFusionObservations(50)
	obs200 := syntheticFusionObservations(200)

	allocs50 := testing.AllocsPerRun(5, func() {
		_ = fuseDeviceInventory(obs50)
	})
	allocs200 := testing.AllocsPerRun(5, func() {
		_ = fuseDeviceInventory(obs200)
	})

	ratio := allocs200 / allocs50
	if allocs200 >= 6*allocs50 {
		t.Fatalf("allocs scaling too high: 50 devices = %.0f allocs/run, 200 devices = %.0f allocs/run (ratio %.2fx, want < 6x)",
			allocs50, allocs200, ratio)
	}
}

func BenchmarkFuseDeviceInventory(b *testing.B) {
	for _, deviceCount := range []int{254, 1000} {
		observations := syntheticFusionObservations(deviceCount)
		b.Run(fmt.Sprintf("%d_devices", deviceCount), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				_ = fuseDeviceInventory(observations)
			}
		})
	}
}
