package profiles

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"io"
	"math/bits"
	"net/netip"
	"strings"
)

const (
	srsMagicHeader           = "SRS"
	srsMinVersion            = 1
	srsMaxVersion            = 4
	srsDomainSetVerLegacy    = 0                // sing-box domain.Matcher.Write() emits 0 and its reader ignores the byte
	srsDomainSetVerStandard  = 1                // alternate/fixture writer version accepted for compatibility
	maxSRSDecompressedBytes  = 64 * 1024 * 1024 // 64 MiB decompression cap against zlib bombs
	maxSRSTrieNodes          = 4 * 1024 * 1024
	maxSRSDomainLen          = 260 // 253 DNS max + leading \r./\n. marker
	maxSRSIPRanges           = 1024 * 1024
	maxSRSNestedLogicalDepth = 8
)

const (
	srsRuleTypeDefault uint8 = 0
	srsRuleTypeLogical uint8 = 1
)

const (
	srsItemQueryType               uint8 = 0
	srsItemNetwork                 uint8 = 1
	srsItemDomain                  uint8 = 2
	srsItemDomainKeyword           uint8 = 3
	srsItemDomainRegex             uint8 = 4
	srsItemSourceIPCIDR            uint8 = 5
	srsItemIPCIDR                  uint8 = 6
	srsItemSourcePort              uint8 = 7
	srsItemSourcePortRange         uint8 = 8
	srsItemPort                    uint8 = 9
	srsItemPortRange               uint8 = 10
	srsItemProcessName             uint8 = 11
	srsItemProcessPath             uint8 = 12
	srsItemPackageName             uint8 = 13
	srsItemWIFISSID                uint8 = 14
	srsItemWIFIBSSID               uint8 = 15
	srsItemAdGuardDomain           uint8 = 16
	srsItemProcessPathRegex        uint8 = 17
	srsItemNetworkType             uint8 = 18
	srsItemNetworkIsExpensive      uint8 = 19
	srsItemNetworkIsConstrained    uint8 = 20
	srsItemNetworkInterfaceAddress uint8 = 21
	srsItemDefaultInterfaceAddress uint8 = 22
	srsItemFinal                   uint8 = 0xFF
)

// IsSRSPayload reports whether raw begins with the 3-byte "SRS" binary rule-set header.
func IsSRSPayload(raw []byte) bool {
	return len(raw) >= 4 && raw[0] == 'S' && raw[1] == 'R' && raw[2] == 'S'
}

// DecodeSRSRuleSet performs a clean-room decode of a sing-box binary .srs rule-set
// (versions 1..4) into validated, deduplicated RuleSetEntries.
func DecodeSRSRuleSet(raw []byte) (RuleSetLineReport, error) {
	if len(raw) < 4 || string(raw[:3]) != srsMagicHeader {
		return RuleSetLineReport{}, fmt.Errorf("%w: missing SRS magic header", ErrRuleSetInvalidPayload)
	}
	ver := raw[3]
	if ver < srsMinVersion || ver > srsMaxVersion {
		return RuleSetLineReport{}, fmt.Errorf("%w: unsupported SRS version %d (supported %d..%d)", ErrRuleSetInvalidPayload, ver, srsMinVersion, srsMaxVersion)
	}

	zr, err := zlib.NewReader(bytes.NewReader(raw[4:]))
	if err != nil {
		return RuleSetLineReport{}, fmt.Errorf("%w: invalid SRS zlib stream: %s", ErrRuleSetInvalidPayload, RedactError(err))
	}
	defer zr.Close()

	inflated, err := io.ReadAll(io.LimitReader(zr, maxSRSDecompressedBytes+1))
	if err != nil {
		return RuleSetLineReport{}, fmt.Errorf("%w: failed to decompress SRS payload: %s", ErrRuleSetInvalidPayload, RedactError(err))
	}
	if len(inflated) > maxSRSDecompressedBytes {
		return RuleSetLineReport{}, fmt.Errorf("%w: decompressed SRS exceeds %d bytes", ErrRuleSetTooLarge, maxSRSDecompressedBytes)
	}

	rd := &srsReader{buf: inflated}
	ruleCount, err := rd.readUvarint()
	if err != nil {
		return RuleSetLineReport{}, fmt.Errorf("%w: truncated SRS rule count", ErrRuleSetInvalidPayload)
	}
	if ruleCount > MaxRemoteRuleSetEntries {
		return RuleSetLineReport{}, fmt.Errorf("%w: SRS rule count %d exceeds %d", ErrRuleSetTooLarge, ruleCount, MaxRemoteRuleSetEntries)
	}

	var acc srsEntryAccumulator
	acc.init()
	for i := uint64(0); i < ruleCount; i++ {
		if err := decodeSRSRule(rd, &acc, 0); err != nil {
			return RuleSetLineReport{}, err
		}
		if acc.entries.EntryCount() > MaxRemoteRuleSetEntries {
			return RuleSetLineReport{}, fmt.Errorf("%w: SRS rule set exceeds %d entries", ErrRuleSetTooLarge, MaxRemoteRuleSetEntries)
		}
	}

	rep := acc.toReport(ver)
	if rep.Entries.EntryCount() > MaxRemoteRuleSetEntries {
		return rep, fmt.Errorf("%w: SRS rule set exceeds %d entries", ErrRuleSetTooLarge, MaxRemoteRuleSetEntries)
	}
	if rep.Entries.EntryCount() == 0 {
		if len(rep.UnsupportedPredicates) > 0 {
			return rep, fmt.Errorf("%w: SRS contains only unsupported predicates (%s) which cannot be safely broadened", ErrRuleSetInvalidPayload, strings.Join(rep.UnsupportedPredicates, ", "))
		}
		return rep, fmt.Errorf("%w: SRS rule set contains zero supported entries", ErrRuleSetInvalidPayload)
	}
	return rep, nil
}

type srsReader struct {
	buf []byte
	pos int
}

func (r *srsReader) remaining() int {
	return len(r.buf) - r.pos
}

func (r *srsReader) readByte() (byte, error) {
	if r.pos >= len(r.buf) {
		return 0, io.ErrUnexpectedEOF
	}
	b := r.buf[r.pos]
	r.pos++
	return b, nil
}

func (r *srsReader) readBytes(n uint64) ([]byte, error) {
	if n > uint64(r.remaining()) {
		return nil, io.ErrUnexpectedEOF
	}
	end := r.pos + int(n)
	out := r.buf[r.pos:end]
	r.pos = end
	return out, nil
}

func (r *srsReader) readUint64BE() (uint64, error) {
	b, err := r.readBytes(8)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint64(b), nil
}

func (r *srsReader) readUvarint() (uint64, error) {
	var x uint64
	var s uint
	for i := 0; i < binary.MaxVarintLen64; i++ {
		b, err := r.readByte()
		if err != nil {
			return 0, err
		}
		if b < 0x80 {
			if i == binary.MaxVarintLen64-1 && b > 1 {
				return 0, fmt.Errorf("varint overflow")
			}
			return x | uint64(b)<<s, nil
		}
		x |= uint64(b&0x7f) << s
		s += 7
	}
	return 0, fmt.Errorf("varint overflow")
}

func (r *srsReader) readString() (string, error) {
	n, err := r.readUvarint()
	if err != nil {
		return "", err
	}
	b, err := r.readBytes(n)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func (r *srsReader) readStringSlice(maxItems uint64) ([]string, error) {
	count, err := r.readUvarint()
	if err != nil {
		return nil, err
	}
	if count > maxItems || count > uint64(r.remaining()) {
		return nil, fmt.Errorf("%w: SRS string array count %d out of bounds", ErrRuleSetInvalidPayload, count)
	}
	out := make([]string, count)
	for i := uint64(0); i < count; i++ {
		s, err := r.readString()
		if err != nil {
			return nil, err
		}
		out[i] = s
	}
	return out, nil
}

func (r *srsReader) skipUint16Slice() error {
	count, err := r.readUvarint()
	if err != nil {
		return err
	}
	if count > uint64(r.remaining()/2) {
		return io.ErrUnexpectedEOF
	}
	r.pos += int(count * 2)
	return nil
}

func (r *srsReader) skipUint8Slice() error {
	count, err := r.readUvarint()
	if err != nil {
		return err
	}
	_, err = r.readBytes(count)
	return err
}

func decodeSRSRule(rd *srsReader, acc *srsEntryAccumulator, depth int) error {
	if depth > maxSRSNestedLogicalDepth {
		return fmt.Errorf("%w: SRS logical rule nesting too deep", ErrRuleSetInvalidPayload)
	}
	ruleType, err := rd.readByte()
	if err != nil {
		return fmt.Errorf("%w: truncated SRS rule header", ErrRuleSetInvalidPayload)
	}

	switch ruleType {
	case srsRuleTypeDefault:
		var ruleDomains, ruleSuffixes, ruleKeywords, ruleCIDRs []string
		var unsupportedItems []string
		for {
			itemType, err := rd.readByte()
			if err != nil {
				return fmt.Errorf("%w: truncated SRS rule item", ErrRuleSetInvalidPayload)
			}
			if itemType == srsItemFinal {
				break
			}
			switch itemType {
			case srsItemQueryType, srsItemSourcePort, srsItemPort:
				if err := rd.skipUint16Slice(); err != nil {
					return fmt.Errorf("%w: corrupt SRS uint16 item %d", ErrRuleSetInvalidPayload, itemType)
				}
				unsupportedItems = append(unsupportedItems, srsItemName(itemType))
			case srsItemNetwork, srsItemDomainRegex, srsItemSourcePortRange, srsItemPortRange,
				srsItemProcessName, srsItemProcessPath, srsItemPackageName,
				srsItemWIFISSID, srsItemWIFIBSSID, srsItemProcessPathRegex:
				if _, err := rd.readStringSlice(MaxRemoteRuleSetEntries); err != nil {
					return fmt.Errorf("%w: corrupt SRS string item %d", ErrRuleSetInvalidPayload, itemType)
				}
				unsupportedItems = append(unsupportedItems, srsItemName(itemType))
			case srsItemDomain:
				doms, sufs, err := decodeSRSSuccinctDomainSet(rd, true)
				if err != nil {
					return err
				}
				ruleDomains = append(ruleDomains, doms...)
				ruleSuffixes = append(ruleSuffixes, sufs...)
			case srsItemAdGuardDomain:
				if _, _, err := decodeSRSSuccinctDomainSet(rd, false); err != nil {
					return err
				}
				unsupportedItems = append(unsupportedItems, srsItemName(itemType))
			case srsItemDomainKeyword:
				kws, err := rd.readStringSlice(MaxRemoteRuleSetEntries)
				if err != nil {
					return fmt.Errorf("%w: corrupt SRS domain_keyword item", ErrRuleSetInvalidPayload)
				}
				ruleKeywords = append(ruleKeywords, kws...)
			case srsItemSourceIPCIDR, srsItemDefaultInterfaceAddress:
				if _, err := decodeSRSIPSet(rd, false); err != nil {
					return err
				}
				unsupportedItems = append(unsupportedItems, srsItemName(itemType))
			case srsItemIPCIDR:
				cidrs, err := decodeSRSIPSet(rd, true)
				if err != nil {
					return err
				}
				ruleCIDRs = append(ruleCIDRs, cidrs...)
			case srsItemNetworkType:
				if err := rd.skipUint8Slice(); err != nil {
					return fmt.Errorf("%w: corrupt SRS network_type item", ErrRuleSetInvalidPayload)
				}
				unsupportedItems = append(unsupportedItems, srsItemName(itemType))
			case srsItemNetworkIsExpensive, srsItemNetworkIsConstrained:
				// Zero-payload boolean presence flag in SRS v3+.
				unsupportedItems = append(unsupportedItems, srsItemName(itemType))
			case srsItemNetworkInterfaceAddress:
				mapLen, err := rd.readUvarint()
				if err != nil || mapLen > 64 {
					return fmt.Errorf("%w: corrupt SRS network_interface_address item", ErrRuleSetInvalidPayload)
				}
				for k := uint64(0); k < mapLen; k++ {
					if _, err := rd.readByte(); err != nil {
						return fmt.Errorf("%w: truncated SRS interface strategy", ErrRuleSetInvalidPayload)
					}
					if _, err := decodeSRSIPSet(rd, false); err != nil {
						return err
					}
				}
				unsupportedItems = append(unsupportedItems, srsItemName(itemType))
			default:
				return fmt.Errorf("%w: unsupported SRS rule item type %d", ErrRuleSetInvalidPayload, itemType)
			}
		}

		invertByte, err := rd.readByte()
		if err != nil {
			return fmt.Errorf("%w: truncated SRS invert flag", ErrRuleSetInvalidPayload)
		}
		if invertByte != 0 {
			acc.addUnsupported("invert")
			return nil
		}
		// R3 safety: NEVER silently broaden a rule that ANDs supported matchers with an
		// unsupported constraining predicate (e.g. domain + port, domain + source_ip_cidr, wifi_ssid)!
		// Exception: pure domain_regex / adguard_domain in standard geosite sets are OR-siblings
		// alongside domain/suffixes in sing-box's rule-set format ONLY when they are the sole extra item
		// and not a narrowing filter like port/network/source_ip/wifi/process.
		narrowing := false
		for _, uname := range unsupportedItems {
			acc.addUnsupported(uname)
			if uname != "domain_regex" && uname != "adguard_domain" {
				narrowing = true
			}
		}
		if narrowing {
			return nil
		}
		for _, s := range ruleSuffixes {
			acc.addSuffix(s)
			if acc.entries.EntryCount() > MaxRemoteRuleSetEntries {
				return fmt.Errorf("%w: SRS rule set exceeds %d entries", ErrRuleSetTooLarge, MaxRemoteRuleSetEntries)
			}
		}
		for _, d := range ruleDomains {
			acc.addDomain(d)
			if acc.entries.EntryCount() > MaxRemoteRuleSetEntries {
				return fmt.Errorf("%w: SRS rule set exceeds %d entries", ErrRuleSetTooLarge, MaxRemoteRuleSetEntries)
			}
		}
		for _, kw := range ruleKeywords {
			acc.addKeyword(kw)
			if acc.entries.EntryCount() > MaxRemoteRuleSetEntries {
				return fmt.Errorf("%w: SRS rule set exceeds %d entries", ErrRuleSetTooLarge, MaxRemoteRuleSetEntries)
			}
		}
		for _, c := range ruleCIDRs {
			acc.addCIDR(c)
			if acc.entries.EntryCount() > MaxRemoteRuleSetEntries {
				return fmt.Errorf("%w: SRS rule set exceeds %d entries", ErrRuleSetTooLarge, MaxRemoteRuleSetEntries)
			}
		}
		return nil

	case srsRuleTypeLogical:
		mode, err := rd.readByte()
		if err != nil {
			return fmt.Errorf("%w: truncated SRS logical mode", ErrRuleSetInvalidPayload)
		}
		subCount, err := rd.readUvarint()
		if err != nil || subCount > MaxRemoteRuleSetEntries {
			return fmt.Errorf("%w: invalid SRS logical sub-rule count", ErrRuleSetInvalidPayload)
		}
		var subAcc srsEntryAccumulator
		subAcc.init()
		for i := uint64(0); i < subCount; i++ {
			if err := decodeSRSRule(rd, &subAcc, depth+1); err != nil {
				return err
			}
		}
		invertByte, err := rd.readByte()
		if err != nil {
			return fmt.Errorf("%w: truncated SRS logical invert flag", ErrRuleSetInvalidPayload)
		}
		for _, u := range subAcc.unsupported {
			acc.addUnsupported(u)
		}
		if invertByte != 0 {
			acc.addUnsupported("logical_invert")
			return nil
		}
		if mode != 1 {
			acc.addUnsupported("logical_and")
			return nil
		}
		// Only merge positive OR logical rules into flat union RuleSetEntries.
		for _, s := range subAcc.entries.Suffixes {
			acc.addSuffix(s)
		}
		for _, d := range subAcc.entries.Domains {
			acc.addDomain(d)
		}
		for _, kw := range subAcc.entries.Keywords {
			acc.addKeyword(kw)
		}
		for _, c := range subAcc.entries.CIDRs {
			acc.addCIDR(c)
		}
		return nil

	default:
		return fmt.Errorf("%w: unknown SRS rule type %d", ErrRuleSetInvalidPayload, ruleType)
	}
}

// decodeSRSSuccinctDomainSet decodes a LOUDS succinct bitmap domain set from rd.
// When extract is false, it validates stream framing and skips extraction.
func decodeSRSSuccinctDomainSet(rd *srsReader, extract bool) (domains []string, suffixes []string, err error) {
	ver, err := rd.readByte()
	if err != nil {
		return nil, nil, fmt.Errorf("%w: truncated SRS domain set version", ErrRuleSetInvalidPayload)
	}
	// sing-box's domain.Matcher.Write() writes version 0 (its ReadMatcher ignores the byte),
	// and MetaCubeX/SagerNet/Hiddify/RunetFreedom rule-sets currently ship version 0 while
	// some legacy/test writers emit version 1. Keep rejecting any other version.
	if ver != srsDomainSetVerLegacy && ver != srsDomainSetVerStandard {
		return nil, nil, fmt.Errorf("%w: unsupported SRS domain set version %d", ErrRuleSetInvalidPayload, ver)
	}

	leavesCount, err := rd.readUvarint()
	if err != nil || leavesCount > uint64(rd.remaining()/8) {
		return nil, nil, fmt.Errorf("%w: corrupt SRS domain leaves bitmap", ErrRuleSetInvalidPayload)
	}
	leaves := make([]uint64, leavesCount)
	for i := uint64(0); i < leavesCount; i++ {
		w, err := rd.readUint64BE()
		if err != nil {
			return nil, nil, fmt.Errorf("%w: truncated SRS domain leaves word", ErrRuleSetInvalidPayload)
		}
		leaves[i] = w
	}

	bmCount, err := rd.readUvarint()
	if err != nil || bmCount > uint64(rd.remaining()/8) {
		return nil, nil, fmt.Errorf("%w: corrupt SRS domain label bitmap", ErrRuleSetInvalidPayload)
	}
	labelBM := make([]uint64, bmCount)
	for i := uint64(0); i < bmCount; i++ {
		w, err := rd.readUint64BE()
		if err != nil {
			return nil, nil, fmt.Errorf("%w: truncated SRS domain label bitmap word", ErrRuleSetInvalidPayload)
		}
		labelBM[i] = w
	}

	labelsLen, err := rd.readUvarint()
	if err != nil {
		return nil, nil, fmt.Errorf("%w: corrupt SRS domain labels length", ErrRuleSetInvalidPayload)
	}
	if labelsLen > maxSRSTrieNodes {
		return nil, nil, fmt.Errorf("%w: SRS domain labels length %d exceeds %d node cap", ErrRuleSetTooLarge, labelsLen, maxSRSTrieNodes)
	}
	if labelsLen > uint64(rd.remaining()) {
		return nil, nil, fmt.Errorf("%w: corrupt SRS domain labels length", ErrRuleSetInvalidPayload)
	}
	labels, err := rd.readBytes(labelsLen)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: truncated SRS domain labels", ErrRuleSetInvalidPayload)
	}

	if !extract || len(labels) == 0 && len(leaves) == 0 {
		return nil, nil, nil
	}

	// Reconstruct LOUDS tree in a single linear pass:
	// - node 0 is root.
	// - 0-bit in labelBM -> outgoing edge labeled labels[labelIdx] to new child node len(parents).
	// - 1-bit in labelBM -> end of current node's outgoing edges (advance curNode++).
	parents := make([]int32, 1, len(labels)+1)
	edgeChar := make([]byte, 1, len(labels)+1)
	parents[0] = -1

	totalBits := len(labelBM) * 64
	curNode := 0
	labelIdx := 0
	for bmIdx := 0; bmIdx < totalBits && curNode < len(parents); bmIdx++ {
		bit := (labelBM[bmIdx>>6] >> uint(bmIdx&63)) & 1
		if bit == 0 {
			if labelIdx >= len(labels) {
				break
			}
			if len(parents) >= maxSRSTrieNodes {
				return nil, nil, fmt.Errorf("%w: SRS domain trie exceeds node cap", ErrRuleSetTooLarge)
			}
			parents = append(parents, int32(curNode))
			edgeChar = append(edgeChar, labels[labelIdx])
			labelIdx++
		} else {
			curNode++
		}
	}

	suffixSeen := make(map[string]bool)
	var rawExact []string
	buf := make([]byte, 0, maxSRSDomainLen)

	for nodeID := 1; nodeID < len(parents); nodeID++ {
		wIdx := nodeID >> 6
		if wIdx >= len(leaves) {
			break
		}
		if ((leaves[wIdx] >> uint(nodeID&63)) & 1) == 0 {
			continue
		}
		// Since domains were reversed byte-by-byte on insertion into the trie,
		// walking from leaf nodeID back up to root 0 yields the forward string.
		// Cap walk depth at maxSRSDomainLen to prevent O(N^2) CPU/memory bombs on
		// adversarial linear LOUDS chains.
		buf = buf[:0]
		oversized := false
		for cur := int32(nodeID); cur > 0; cur = parents[cur] {
			if len(buf) >= maxSRSDomainLen {
				oversized = true
				break
			}
			buf = append(buf, edgeChar[cur])
		}
		if oversized || len(buf) == 0 {
			continue
		}
		switch buf[0] {
		case '\r', '\n':
			rest := strings.TrimPrefix(string(buf[1:]), ".")
			if rest != "" && !suffixSeen[rest] {
				suffixSeen[rest] = true
				suffixes = append(suffixes, rest)
			}
		default:
			s := string(buf)
			if strings.HasPrefix(s, ".") {
				rest := strings.TrimPrefix(s, ".")
				if rest != "" && !suffixSeen[rest] {
					suffixSeen[rest] = true
					suffixes = append(suffixes, rest)
				}
			} else {
				rawExact = append(rawExact, s)
			}
		}
		if len(suffixes)+len(rawExact) > MaxRemoteRuleSetEntries*2 {
			return nil, nil, fmt.Errorf("%w: SRS domain set exceeds %d entries", ErrRuleSetTooLarge, MaxRemoteRuleSetEntries)
		}
	}

	// Legacy v1 SRS domain sets emit both exact "example.com" and suffix "\r.example.com"
	// for a suffix entry; omit exact entries already covered by an identical suffix.
	for _, d := range rawExact {
		if !suffixSeen[d] {
			domains = append(domains, d)
			if len(suffixes)+len(domains) > MaxRemoteRuleSetEntries {
				return nil, nil, fmt.Errorf("%w: SRS domain set exceeds %d entries", ErrRuleSetTooLarge, MaxRemoteRuleSetEntries)
			}
		}
	}
	if len(suffixes)+len(domains) > MaxRemoteRuleSetEntries {
		return nil, nil, fmt.Errorf("%w: SRS domain set exceeds %d entries", ErrRuleSetTooLarge, MaxRemoteRuleSetEntries)
	}
	return domains, suffixes, nil
}

func decodeSRSIPSet(rd *srsReader, extract bool) ([]string, error) {
	ver, err := rd.readByte()
	if err != nil {
		return nil, fmt.Errorf("%w: truncated SRS IPSet version", ErrRuleSetInvalidPayload)
	}
	if ver != 1 {
		return nil, fmt.Errorf("%w: unsupported SRS IPSet version %d", ErrRuleSetInvalidPayload, ver)
	}
	rangeCount, err := rd.readUint64BE()
	if err != nil {
		return nil, fmt.Errorf("%w: truncated SRS IPSet range count", ErrRuleSetInvalidPayload)
	}
	if rangeCount > maxSRSIPRanges || rangeCount > uint64(rd.remaining()/10) {
		return nil, fmt.Errorf("%w: SRS IPSet range count %d out of bounds", ErrRuleSetInvalidPayload, rangeCount)
	}

	var cidrs []string
	for i := uint64(0); i < rangeCount; i++ {
		fromLen, err := rd.readUvarint()
		if err != nil || (fromLen != 4 && fromLen != 16) {
			return nil, fmt.Errorf("%w: invalid SRS IPSet from-address length", ErrRuleSetInvalidPayload)
		}
		fromBytes, err := rd.readBytes(fromLen)
		if err != nil {
			return nil, fmt.Errorf("%w: truncated SRS IPSet from-address", ErrRuleSetInvalidPayload)
		}
		toLen, err := rd.readUvarint()
		if err != nil || toLen != fromLen {
			return nil, fmt.Errorf("%w: invalid SRS IPSet to-address length", ErrRuleSetInvalidPayload)
		}
		toBytes, err := rd.readBytes(toLen)
		if err != nil {
			return nil, fmt.Errorf("%w: truncated SRS IPSet to-address", ErrRuleSetInvalidPayload)
		}
		if !extract {
			continue
		}
		if fromLen == 4 {
			start := binary.BigEndian.Uint32(fromBytes)
			end := binary.BigEndian.Uint32(toBytes)
			if start > end {
				return nil, fmt.Errorf("%w: inverted IPv4 range in SRS IPSet", ErrRuleSetInvalidPayload)
			}
			var capped bool
			cidrs, capped = appendIPv4RangeCIDRsBounded(cidrs, start, end, MaxRemoteRuleSetEntries)
			if capped {
				return nil, fmt.Errorf("%w: SRS IPSet exceeds %d CIDR entries", ErrRuleSetTooLarge, MaxRemoteRuleSetEntries)
			}
		} else {
			startHi := binary.BigEndian.Uint64(fromBytes[:8])
			startLo := binary.BigEndian.Uint64(fromBytes[8:])
			endHi := binary.BigEndian.Uint64(toBytes[:8])
			endLo := binary.BigEndian.Uint64(toBytes[8:])
			if cmpUint128(startHi, startLo, endHi, endLo) > 0 {
				return nil, fmt.Errorf("%w: inverted IPv6 range in SRS IPSet", ErrRuleSetInvalidPayload)
			}
			var capped bool
			cidrs, capped = appendIPv6RangeCIDRsBounded(cidrs, startHi, startLo, endHi, endLo, MaxRemoteRuleSetEntries)
			if capped {
				return nil, fmt.Errorf("%w: SRS IPSet exceeds %d CIDR entries", ErrRuleSetTooLarge, MaxRemoteRuleSetEntries)
			}
		}
	}
	return cidrs, nil
}

func appendIPv4RangeCIDRsBounded(dst []string, start, end uint32, maxEntries int) ([]string, bool) {
	cur := start
	for {
		if len(dst) >= maxEntries {
			return dst, true
		}
		tz := 32
		if cur != 0 {
			tz = bits.TrailingZeros32(cur)
		}
		rem := uint64(end) - uint64(cur) + 1
		maxBits := 63 - bits.LeadingZeros64(rem)
		hostBits := min(tz, maxBits)
		pfxLen := 32 - hostBits

		var b [4]byte
		binary.BigEndian.PutUint32(b[:], cur)
		dst = append(dst, netip.PrefixFrom(netip.AddrFrom4(b), pfxLen).Masked().String())

		if hostBits == 32 {
			break
		}
		step := uint64(1) << uint(hostBits)
		if uint64(cur)+step > uint64(end) {
			break
		}
		cur += uint32(step)
	}
	return dst, false
}

type uint128 struct {
	hi uint64
	lo uint64
}

func cmpUint128(aHi, aLo, bHi, bLo uint64) int {
	if aHi < bHi {
		return -1
	}
	if aHi > bHi {
		return 1
	}
	if aLo < bLo {
		return -1
	}
	if aLo > bLo {
		return 1
	}
	return 0
}

func subUint128(a, b uint128) uint128 {
	lo, borrow := bits.Sub64(a.lo, b.lo, 0)
	hi, _ := bits.Sub64(a.hi, b.hi, borrow)
	return uint128{hi: hi, lo: lo}
}

func addUint128(a, b uint128) (uint128, uint64) {
	lo, carry := bits.Add64(a.lo, b.lo, 0)
	hi, carry2 := bits.Add64(a.hi, b.hi, carry)
	return uint128{hi: hi, lo: lo}, carry2
}

func trailingZeros128(v uint128) int {
	if v.lo != 0 {
		return bits.TrailingZeros64(v.lo)
	}
	if v.hi != 0 {
		return 64 + bits.TrailingZeros64(v.hi)
	}
	return 128
}

func floorLog2PlusOne128(diff uint128) int {
	// Computes floor(log2(diff + 1)) for diff in [0, 2^128 - 1].
	rem, overflow := addUint128(diff, uint128{lo: 1})
	if overflow != 0 {
		return 128
	}
	if rem.hi != 0 {
		return 64 + (63 - bits.LeadingZeros64(rem.hi))
	}
	return 63 - bits.LeadingZeros64(rem.lo)
}

func shiftLeft1(n int) uint128 {
	if n < 64 {
		return uint128{lo: uint64(1) << uint(n)}
	}
	return uint128{hi: uint64(1) << uint(n-64)}
}

func appendIPv6RangeCIDRsBounded(dst []string, startHi, startLo, endHi, endLo uint64, maxEntries int) ([]string, bool) {
	cur := uint128{hi: startHi, lo: startLo}
	end := uint128{hi: endHi, lo: endLo}
	for {
		if len(dst) >= maxEntries {
			return dst, true
		}
		tz := trailingZeros128(cur)
		maxBits := floorLog2PlusOne128(subUint128(end, cur))
		hostBits := min(tz, maxBits)
		pfxLen := 128 - hostBits

		var b [16]byte
		binary.BigEndian.PutUint64(b[:8], cur.hi)
		binary.BigEndian.PutUint64(b[8:], cur.lo)
		dst = append(dst, netip.PrefixFrom(netip.AddrFrom16(b), pfxLen).Masked().String())

		if hostBits == 128 {
			break
		}
		step := shiftLeft1(hostBits)
		next, overflow := addUint128(cur, step)
		if overflow != 0 || cmpUint128(next.hi, next.lo, end.hi, end.lo) > 0 {
			break
		}
		cur = next
	}
	return dst, false
}

func srsItemName(itemType uint8) string {
	switch itemType {
	case srsItemQueryType:
		return "query_type"
	case srsItemNetwork:
		return "network"
	case srsItemDomainRegex:
		return "domain_regex"
	case srsItemSourceIPCIDR:
		return "source_ip_cidr"
	case srsItemSourcePort:
		return "source_port"
	case srsItemSourcePortRange:
		return "source_port_range"
	case srsItemPort:
		return "port"
	case srsItemPortRange:
		return "port_range"
	case srsItemProcessName:
		return "process_name"
	case srsItemProcessPath:
		return "process_path"
	case srsItemPackageName:
		return "package_name"
	case srsItemWIFISSID:
		return "wifi_ssid"
	case srsItemWIFIBSSID:
		return "wifi_bssid"
	case srsItemAdGuardDomain:
		return "adguard_domain"
	case srsItemProcessPathRegex:
		return "process_path_regex"
	case srsItemNetworkType:
		return "network_type"
	case srsItemNetworkIsExpensive:
		return "network_is_expensive"
	case srsItemNetworkIsConstrained:
		return "network_is_constrained"
	case srsItemNetworkInterfaceAddress:
		return "network_interface_address"
	case srsItemDefaultInterfaceAddress:
		return "default_interface_address"
	default:
		return fmt.Sprintf("item_%d", itemType)
	}
}

type srsEntryAccumulator struct {
	entries         RuleSetEntries
	seenDom         map[string]bool
	seenSuf         map[string]bool
	seenKw          map[string]bool
	seenCIDR        map[string]bool
	seenUnsupported map[string]bool
	unsupported     []string
	duplicates      int
}

func (a *srsEntryAccumulator) init() {
	a.seenDom = make(map[string]bool)
	a.seenSuf = make(map[string]bool)
	a.seenKw = make(map[string]bool)
	a.seenCIDR = make(map[string]bool)
	a.seenUnsupported = make(map[string]bool)
}

func (a *srsEntryAccumulator) addUnsupported(name string) {
	if name == "" || a.seenUnsupported[name] {
		return
	}
	a.seenUnsupported[name] = true
	a.unsupported = append(a.unsupported, name)
}

func (a *srsEntryAccumulator) addDomain(raw string) {
	dom, err := normalizeAndValidateDomain(raw, false)
	if err != nil {
		return
	}
	if a.seenDom[dom] || a.seenSuf[dom] {
		a.duplicates++
		return
	}
	a.seenDom[dom] = true
	a.entries.Domains = append(a.entries.Domains, dom)
}

func (a *srsEntryAccumulator) addSuffix(raw string) {
	dom, err := normalizeAndValidateDomain(raw, true)
	if err != nil {
		return
	}
	if a.seenSuf[dom] {
		a.duplicates++
		return
	}
	a.seenSuf[dom] = true
	a.entries.Suffixes = append(a.entries.Suffixes, dom)
}

func (a *srsEntryAccumulator) addKeyword(raw string) {
	kw, err := normalizeAndValidateKeyword(raw)
	if err != nil {
		return
	}
	if a.seenKw[kw] {
		a.duplicates++
		return
	}
	a.seenKw[kw] = true
	a.entries.Keywords = append(a.entries.Keywords, kw)
}

func (a *srsEntryAccumulator) addCIDR(raw string) {
	c, err := normalizeAndValidateCIDR(raw)
	if err != nil {
		return
	}
	if a.seenCIDR[c] {
		a.duplicates++
		return
	}
	a.seenCIDR[c] = true
	a.entries.CIDRs = append(a.entries.CIDRs, c)
}

func (a *srsEntryAccumulator) toReport(ver uint8) RuleSetLineReport {
	var rep RuleSetLineReport
	rep.Entries = a.entries
	rep.DetectedVersion = fmt.Sprintf("srs-v%d", ver)
	if len(a.unsupported) > 0 {
		rep.UnsupportedPredicates = append([]string(nil), a.unsupported...)
	}
	if a.duplicates > 0 {
		rep.Duplicates = make([]RuleSetDuplicate, min(a.duplicates, 32))
	}
	return rep
}
