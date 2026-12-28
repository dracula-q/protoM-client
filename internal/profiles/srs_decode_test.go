package profiles

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"testing"
)

// encodeTestSuccinctSet builds a valid LOUDS succinct bitmap domain set matching
// the exact binary wire layout decoded by decodeSRSSuccinctDomainSet.
func encodeTestSuccinctSet(exactDomains, suffixes []string) []byte {
	return encodeTestSuccinctSetVersion(1, exactDomains, suffixes)
}

func encodeTestSuccinctSetVersion(version byte, exactDomains, suffixes []string) []byte {
	var keys []string
	seen := make(map[string]bool)
	reverseBytes := func(s string) string {
		b := []byte(s)
		for i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {
			b[i], b[j] = b[j], b[i]
		}
		return string(b)
	}
	addKey := func(k string) {
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	for _, s := range suffixes {
		if strings.HasPrefix(s, ".") {
			addKey(reverseBytes("\r" + s))
		} else {
			addKey(reverseBytes("\n" + s))
		}
	}
	for _, d := range exactDomains {
		addKey(reverseBytes(d))
	}
	sort.Strings(keys)

	type trieNode struct {
		isLeaf   bool
		edgeCh   []byte
		children []*trieNode
	}
	root := &trieNode{}
	for _, k := range keys {
		cur := root
		for i := 0; i < len(k); i++ {
			ch := k[i]
			idx := -1
			for ci, c := range cur.edgeCh {
				if c == ch {
					idx = ci
					break
				}
			}
			if idx < 0 {
				child := &trieNode{}
				cur.edgeCh = append(cur.edgeCh, ch)
				cur.children = append(cur.children, child)
				cur = child
			} else {
				cur = cur.children[idx]
			}
		}
		cur.isLeaf = true
	}

	// BFS to emit LOUDS leaves, labelBitmap (0 = edge, 1 = end-of-node), and labels.
	queue := []*trieNode{root}
	var leaves []uint64
	var labelBM []uint64
	var labels []byte

	setBit := func(bm *[]uint64, bitIdx int) {
		w := bitIdx >> 6
		for len(*bm) <= w {
			*bm = append(*bm, 0)
		}
		(*bm)[w] |= uint64(1) << uint(bitIdx&63)
	}
	ensureBitCap := func(bm *[]uint64, bitIdx int) {
		w := bitIdx >> 6
		for len(*bm) <= w {
			*bm = append(*bm, 0)
		}
	}

	bmBit := 0
	for nodeID := 0; nodeID < len(queue); nodeID++ {
		n := queue[nodeID]
		ensureBitCap(&leaves, nodeID)
		if n.isLeaf {
			setBit(&leaves, nodeID)
		}
		for i, ch := range n.edgeCh {
			ensureBitCap(&labelBM, bmBit) // 0-bit = outgoing edge
			labels = append(labels, ch)
			queue = append(queue, n.children[i])
			bmBit++
		}
		setBit(&labelBM, bmBit) // 1-bit = end of node
		bmBit++
	}

	var out bytes.Buffer
	out.WriteByte(version)
	writeUvarint(&out, uint64(len(leaves)))
	for _, w := range leaves {
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], w)
		out.Write(b[:])
	}
	writeUvarint(&out, uint64(len(labelBM)))
	for _, w := range labelBM {
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], w)
		out.Write(b[:])
	}
	writeUvarint(&out, uint64(len(labels)))
	out.Write(labels)
	return out.Bytes()
}

type testIPRange struct {
	from netip.Addr
	to   netip.Addr
}

func encodeTestIPSet(ranges []testIPRange) []byte {
	var out bytes.Buffer
	out.WriteByte(1) // IPSet version 1
	var rc [8]byte
	binary.BigEndian.PutUint64(rc[:], uint64(len(ranges)))
	out.Write(rc[:])
	for _, r := range ranges {
		fb := r.from.AsSlice()
		tb := r.to.AsSlice()
		writeUvarint(&out, uint64(len(fb)))
		out.Write(fb)
		writeUvarint(&out, uint64(len(tb)))
		out.Write(tb)
	}
	return out.Bytes()
}

func writeUvarint(buf *bytes.Buffer, v uint64) {
	var tmp [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(tmp[:], v)
	buf.Write(tmp[:n])
}

func writeSRSStringSlice(buf *bytes.Buffer, items []string) {
	writeUvarint(buf, uint64(len(items)))
	for _, s := range items {
		writeUvarint(buf, uint64(len(s)))
		buf.WriteString(s)
	}
}

func buildTestSRSPayload(version byte, rawStream []byte) []byte {
	var out bytes.Buffer
	out.WriteString("SRS")
	out.WriteByte(version)
	zw, _ := zlib.NewWriterLevel(&out, zlib.BestCompression)
	_, _ = zw.Write(rawStream)
	_ = zw.Close()
	return out.Bytes()
}

func TestSRSDecodeValidDomainsKeywordsCIDRsAndRanges(t *testing.T) {
	var stream bytes.Buffer
	// 4 rules:
	// 1) positive default rule with domain trie, keywords, and IP ranges
	// 2) inverted default rule (must be ignored!)
	// 3) logical OR rule with IPv6 range
	// 4) constrained default rule with port + network_is_expensive + domain (framing parsed,
	//    NEVER silently broadened, reported in UnsupportedPredicates per R3!)
	writeUvarint(&stream, 4)

	// Rule 1: Default Rule (0)
	stream.WriteByte(srsRuleTypeDefault)
	// Domain item
	stream.WriteByte(srsItemDomain)
	stream.Write(encodeTestSuccinctSet(
		[]string{"exact.blocked.example"},
		[]string{".ru", ".xn--p1ai", "rutracker.org"},
	))
	// Keyword item
	stream.WriteByte(srsItemDomainKeyword)
	writeSRSStringSlice(&stream, []string{"antizapret", "meduza"})
	// IPCIDR item: 1 aligned /24 (185.15.56.0..185.15.56.255) + 1 unaligned range (192.0.2.1..192.0.2.6)
	stream.WriteByte(srsItemIPCIDR)
	stream.Write(encodeTestIPSet([]testIPRange{
		{netip.MustParseAddr("185.15.56.0"), netip.MustParseAddr("185.15.56.255")},
		{netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.6")},
	}))
	stream.WriteByte(srsItemFinal)
	stream.WriteByte(0) // invert = false

	// Rule 2: Inverted rule (invert = 1 -> MUST NOT add "inverted.should-skip.example"!)
	stream.WriteByte(srsRuleTypeDefault)
	stream.WriteByte(srsItemDomain)
	stream.Write(encodeTestSuccinctSet([]string{"inverted.should-skip.example"}, nil))
	stream.WriteByte(srsItemFinal)
	stream.WriteByte(1) // invert = true

	// Rule 3: Logical OR rule (mode = 1, invert = 0) with IPv6 /32 range
	stream.WriteByte(srsRuleTypeLogical)
	stream.WriteByte(1) // mode = OR
	writeUvarint(&stream, 1)
	stream.WriteByte(srsRuleTypeDefault)
	stream.WriteByte(srsItemIPCIDR)
	stream.Write(encodeTestIPSet([]testIPRange{
		{netip.MustParseAddr("2a01:5ec0::"), netip.MustParseAddr("2a01:5ec0:ffff:ffff:ffff:ffff:ffff:ffff")},
	}))
	stream.WriteByte(srsItemFinal)
	stream.WriteByte(0)
	stream.WriteByte(0) // logical invert = false

	// Rule 4: Constrained rule with port + network_is_expensive v3 flag -> framing skipped cleanly
	// without broadening "port-only.should-not-broaden.example" to all ports!
	stream.WriteByte(srsRuleTypeDefault)
	stream.WriteByte(srsItemPort)
	writeUvarint(&stream, 2)
	stream.Write([]byte{0x00, 0x50, 0x01, 0xBB}) // 80, 443
	stream.WriteByte(srsItemNetworkIsExpensive)
	stream.WriteByte(srsItemDomain)
	stream.Write(encodeTestSuccinctSet([]string{"port-only.should-not-broaden.example"}, nil))
	stream.WriteByte(srsItemFinal)
	stream.WriteByte(0)

	srsBytes := buildTestSRSPayload(3, stream.Bytes())

	rep, err := ParseRuleSetPayload(srsBytes)
	if err != nil {
		t.Fatalf("ParseRuleSetPayload(.srs): %v", err)
	}
	if rep.DetectedVersion != "srs-v3" {
		t.Fatalf("DetectedVersion = %q, want srs-v3", rep.DetectedVersion)
	}
	if !slices.Equal(rep.Entries.Domains, []string{"exact.blocked.example"}) {
		t.Fatalf("Domains = %v, want [exact.blocked.example]", rep.Entries.Domains)
	}
	for _, wantSuf := range []string{"ru", "xn--p1ai", "rutracker.org"} {
		if !slices.Contains(rep.Entries.Suffixes, wantSuf) {
			t.Fatalf("Suffixes %v missing %q", rep.Entries.Suffixes, wantSuf)
		}
	}
	if !slices.Equal(rep.Entries.Keywords, []string{"antizapret", "meduza"}) {
		t.Fatalf("Keywords = %v, want [antizapret meduza]", rep.Entries.Keywords)
	}
	// 192.0.2.1..192.0.2.6 decomposes into 192.0.2.1/32, 192.0.2.2/31, 192.0.2.4/31, 192.0.2.6/32
	wantCIDRs := []string{
		"185.15.56.0/24",
		"192.0.2.1/32",
		"192.0.2.2/31",
		"192.0.2.4/31",
		"192.0.2.6/32",
		"2a01:5ec0::/32",
	}
	if !slices.Equal(rep.Entries.CIDRs, wantCIDRs) {
		t.Fatalf("CIDRs = %v, want %v", rep.Entries.CIDRs, wantCIDRs)
	}
}

func TestSRSDecodeRejectsCorruptUnsupportedAndTruncatedPayloads(t *testing.T) {
	// 1. Wrong magic
	if _, err := DecodeSRSRuleSet([]byte("BAD\x01xxxx")); !errors.Is(err, ErrRuleSetInvalidPayload) {
		t.Fatalf("expected ErrRuleSetInvalidPayload on bad magic, got %v", err)
	}
	// 2. Unsupported version 0 and 99
	for _, badVer := range []byte{0, 5, 99} {
		raw := buildTestSRSPayload(badVer, []byte{0x01})
		if _, err := ParseRuleSetPayload(raw); !errors.Is(err, ErrRuleSetInvalidPayload) {
			t.Fatalf("expected ErrRuleSetInvalidPayload on SRS version %d, got %v", badVer, err)
		}
	}
	// 3. Corrupt zlib bytes
	if _, err := ParseRuleSetPayload([]byte("SRS\x02not-valid-zlib-data")); !errors.Is(err, ErrRuleSetInvalidPayload) {
		t.Fatalf("expected ErrRuleSetInvalidPayload on corrupt zlib, got %v", err)
	}
	// 4. Truncated rule stream inside valid zlib
	trunc := buildTestSRSPayload(2, []byte{0x02, 0x00, srsItemDomain, 0x01})
	if _, err := ParseRuleSetPayload(trunc); !errors.Is(err, ErrRuleSetInvalidPayload) {
		t.Fatalf("expected ErrRuleSetInvalidPayload on truncated rule, got %v", err)
	}
	// 5. Inverted IPv4 range (start > end)
	var badIPStream bytes.Buffer
	writeUvarint(&badIPStream, 1)
	badIPStream.WriteByte(srsRuleTypeDefault)
	badIPStream.WriteByte(srsItemIPCIDR)
	badIPStream.Write(encodeTestIPSet([]testIPRange{
		{netip.MustParseAddr("10.0.0.10"), netip.MustParseAddr("10.0.0.1")},
	}))
	badIPStream.WriteByte(srsItemFinal)
	badIPStream.WriteByte(0)
	if _, err := ParseRuleSetPayload(buildTestSRSPayload(2, badIPStream.Bytes())); !errors.Is(err, ErrRuleSetInvalidPayload) {
		t.Fatalf("expected ErrRuleSetInvalidPayload on inverted IP range, got %v", err)
	}
	// 6. Zero supported entries
	var emptyStream bytes.Buffer
	writeUvarint(&emptyStream, 0)
	if _, err := ParseRuleSetPayload(buildTestSRSPayload(2, emptyStream.Bytes())); !errors.Is(err, ErrRuleSetInvalidPayload) {
		t.Fatalf("expected ErrRuleSetInvalidPayload on 0-rule SRS, got %v", err)
	}
}

func TestSRSDecodeQuadraticLOUDSChainAndIPv6ExpansionBounded(t *testing.T) {
	// 1. Adversarial <2 KB compressed .srs with a 200,000-node linear LOUDS chain
	//    and ALL leaves bits set to 1 (would cause O(N^2) ~20 GB OOM without maxSRSDomainLen cap!).
	const chainNodes = 200000
	leavesWords := (chainNodes + 64) / 64
	leaves := make([]uint64, leavesWords)
	for i := range leaves {
		leaves[i] = ^uint64(0)
	}
	// Linear chain of chainNodes edges: each node has 1 outgoing edge (0-bit) + end-of-node (1-bit) = 0b10 per node.
	// Bit pattern per 64-bit word: 0xAAAAAAAAAAAAAAAA (bits 0,2,4,...=0 edge, bits 1,3,5,...=1 end-of-node).
	bmBits := (chainNodes + 1) * 2
	bmWords := (bmBits + 63) / 64
	labelBM := make([]uint64, bmWords)
	for i := range labelBM {
		labelBM[i] = 0xAAAAAAAAAAAAAAAA
	}
	labels := bytes.Repeat([]byte{'a'}, chainNodes)

	var domainBuf bytes.Buffer
	domainBuf.WriteByte(1) // matcher version 1
	writeUvarint(&domainBuf, uint64(len(leaves)))
	for _, w := range leaves {
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], w)
		domainBuf.Write(b[:])
	}
	writeUvarint(&domainBuf, uint64(len(labelBM)))
	for _, w := range labelBM {
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], w)
		domainBuf.Write(b[:])
	}
	writeUvarint(&domainBuf, uint64(len(labels)))
	domainBuf.Write(labels)

	var chainStream bytes.Buffer
	writeUvarint(&chainStream, 1)
	chainStream.WriteByte(srsRuleTypeDefault)
	chainStream.WriteByte(srsItemDomain)
	chainStream.Write(domainBuf.Bytes())
	chainStream.WriteByte(srsItemFinal)
	chainStream.WriteByte(0)

	bombSRS := buildTestSRSPayload(2, chainStream.Bytes())
	// Even though nodes 1..63 produce valid short labels ("a", "aa", ...), nodes 261..200000
	// must be skipped in O(1) bounded steps without allocating gigabytes!
	rep, err := ParseRuleSetPayload(bombSRS)
	if err != nil && !errors.Is(err, ErrRuleSetTooLarge) && !errors.Is(err, ErrRuleSetInvalidPayload) {
		t.Fatalf("unexpected error on linear LOUDS chain: %v", err)
	}
	if err == nil && rep.Entries.EntryCount() > 260 {
		t.Fatalf("linear chain emitted %d entries, expected <= 260 valid bounded entries", rep.Entries.EntryCount())
	}

	// 2. Adversarial unaligned IPv6 ranges expanding past MaxRemoteRuleSetEntries must return ErrRuleSetTooLarge!
	// Range [2001:db8:i::1 .. 2001:db8:i:ffff:ffff:ffff:ffff:fffe] expands into ~158 CIDRs per range.
	// 4,000 ranges -> >600,000 CIDRs > MaxRemoteRuleSetEntries (500,000).
	ranges := make([]testIPRange, 4000)
	for i := range ranges {
		var from, to [16]byte
		from[0], from[1], from[2], from[3] = 0x20, 0x01, 0x0d, 0xb8
		binary.BigEndian.PutUint16(from[4:6], uint16(i))
		from[15] = 0x01

		to = from
		for j := 6; j < 16; j++ {
			to[j] = 0xff
		}
		to[15] = 0xfe
		ranges[i] = testIPRange{from: netip.AddrFrom16(from), to: netip.AddrFrom16(to)}
	}
	var ipBombStream bytes.Buffer
	writeUvarint(&ipBombStream, 1)
	ipBombStream.WriteByte(srsRuleTypeDefault)
	ipBombStream.WriteByte(srsItemIPCIDR)
	ipBombStream.Write(encodeTestIPSet(ranges))
	ipBombStream.WriteByte(srsItemFinal)
	ipBombStream.WriteByte(0)

	if _, err := ParseRuleSetPayload(buildTestSRSPayload(2, ipBombStream.Bytes())); !errors.Is(err, ErrRuleSetTooLarge) {
		t.Fatalf("expected ErrRuleSetTooLarge on IPv6 CIDR expansion bomb, got %v", err)
	}
}
