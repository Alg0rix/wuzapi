package main

// Ogg/Opus voice-note inspection and TOC code-3 repacketization.
//
// Native WhatsApp voice notes pack multiple 20ms SILK/Hybrid frames per Opus
// packet (TOC code 3, up to 6x20ms = 120ms) with clean "WhatsApp" OpusTags.
// FFmpeg/libopus emits single-frame packets (TOC code 0). iOS WhatsApp rejects
// code-0 and 48kHz fullband PTT streams ("This audio file is no longer
// available"), while Android tolerates them.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
)

const (
	opusMaxPacketBytes       = 1 << 20 // 1 MiB defensive cap per Ogg packet
	opusMaxFrameBytes        = 1275    // RFC 6716 section 3.2.1 max single frame length
	opusMaxCode3Frames       = 6       // 6x20ms = 120ms, matching native WhatsApp voice notes
	opusMaxCode3Samples48k   = 5760    // RFC 6716 section 3.2.5 max 120ms per Opus packet
	opusMaxVoiceConfig       = 13      // SILK (0..11) and Hybrid SWB (12..13); excludes 48kHz FB/CELT
	oggMaxPacketsPerPage     = 8
	oggMaxSegmentsPerPage    = 255
	oggPageHeaderSize        = 27
	oggHeaderFlagBOS         = 0x02
	oggHeaderFlagEOS         = 0x04
	whatsappOpusVendorString = "WhatsApp"
)

var (
	errNotOggOpus        = errors.New("not an Ogg/Opus stream")
	errNotCode0Opus      = errors.New("Opus stream is not single-frame code 0")
	oggCRCTable          = buildOggCRCTable()
	whatsappOpusTagsBody = buildWhatsAppOpusTags()
)

func buildOggCRCTable() [256]uint32 {
	var table [256]uint32
	for i := range table {
		r := uint32(i) << 24
		for range 8 {
			if r&0x80000000 != 0 {
				r = (r << 1) ^ 0x04c11db7
			} else {
				r <<= 1
			}
		}
		table[i] = r
	}
	return table
}

func oggPageCRC(page []byte) uint32 {
	var crc uint32
	for _, b := range page {
		crc = (crc << 8) ^ oggCRCTable[byte(crc>>24)^b]
	}
	return crc
}

func buildWhatsAppOpusTags() []byte {
	v := whatsappOpusVendorString
	buf := make([]byte, 8+4+len(v)+4)
	copy(buf[0:8], "OpusTags")
	binary.LittleEndian.PutUint32(buf[8:12], uint32(len(v)))
	copy(buf[12:12+len(v)], v)
	binary.LittleEndian.PutUint32(buf[12+len(v):], 0)
	return buf
}

// opusFrameSamples48k returns one Opus frame's duration in 48 kHz samples from
// the 5-bit TOC config (RFC 6716 section 3.1).
func opusFrameSamples48k(config uint8) uint64 {
	c := config & 0x1f
	switch {
	case c < 12:
		return [4]uint64{480, 960, 1920, 2880}[c%4] // 10, 20, 40, 60 ms
	case c < 16:
		if c%2 == 0 {
			return 480 // 10 ms
		}
		return 960 // 20 ms
	default:
		return [4]uint64{120, 240, 480, 960}[c%4] // 2.5, 5, 10, 20 ms
	}
}

type oggOpusInfo struct {
	IsOggOpus    bool
	Channels     uint8
	AllCode0     bool
	HasCode3     bool
	MaxConfig    uint8
	AudioPackets int
	TagCount     uint32
}

// isNativeVoiceCompatible reports whether the file already matches WhatsApp's
// native iOS-playable PTT profile (mono, SILK/Hybrid SWB, code-3 framing, no extra tags).
func (i oggOpusInfo) isNativeVoiceCompatible() bool {
	return i.IsOggOpus && i.Channels == 1 && i.AudioPackets > 0 && i.HasCode3 && i.MaxConfig <= opusMaxVoiceConfig && i.TagCount == 0
}

// canRepacketizeLosslessly reports whether the file is already mono voice-band
// code-0 Ogg/Opus that only needs code-3 repacketization and tag cleanup.
func (i oggOpusInfo) canRepacketizeLosslessly() bool {
	return i.IsOggOpus && i.Channels == 1 && i.AudioPackets > 0 && i.AllCode0 && i.MaxConfig <= opusMaxVoiceConfig
}

type oggPageReader struct {
	r          *bufio.Reader
	serial     uint32
	eosGranule uint64
	hasEOS     bool
	pending    [][]byte
	cur        []byte
	eof        bool
}

func newOggPageReader(r io.Reader) *oggPageReader {
	return &oggPageReader{r: bufio.NewReaderSize(r, 32*1024)}
}

func (o *oggPageReader) nextPacket() ([]byte, error) {
	for len(o.pending) == 0 {
		if o.eof {
			if len(o.cur) > 0 {
				pkt := o.cur
				o.cur = nil
				return pkt, nil
			}
			return nil, io.EOF
		}
		if err := o.readPage(); err != nil {
			if errors.Is(err, io.EOF) {
				o.eof = true
				continue
			}
			return nil, err
		}
	}
	pkt := o.pending[0]
	o.pending = o.pending[1:]
	return pkt, nil
}

func (o *oggPageReader) readPage() error {
	var hdr [oggPageHeaderSize]byte
	if _, err := io.ReadFull(o.r, hdr[:]); err != nil {
		if errors.Is(err, io.EOF) {
			return io.EOF
		}
		return err
	}
	if !bytes.Equal(hdr[0:4], []byte("OggS")) || hdr[4] != 0 {
		return errNotOggOpus
	}
	headerType := hdr[5]
	granule := binary.LittleEndian.Uint64(hdr[6:14])
	o.serial = binary.LittleEndian.Uint32(hdr[14:18])
	nseg := int(hdr[26])

	var segs [255]byte
	if _, err := io.ReadFull(o.r, segs[:nseg]); err != nil {
		return err
	}
	for i := 0; i < nseg; i++ {
		segLen := int(segs[i])
		if len(o.cur)+segLen > opusMaxPacketBytes {
			return errors.New("Ogg packet exceeds size limit")
		}
		start := len(o.cur)
		o.cur = append(o.cur, make([]byte, segLen)...)
		if _, err := io.ReadFull(o.r, o.cur[start:]); err != nil {
			return err
		}
		if segLen < 255 {
			o.pending = append(o.pending, o.cur)
			o.cur = nil
		}
	}
	if headerType&oggHeaderFlagEOS != 0 && granule != math.MaxUint64 {
		o.eosGranule = granule
		o.hasEOS = true
	}
	return nil
}

func parseOpusTagsCount(pkt []byte) (uint32, bool) {
	if len(pkt) < 16 || !bytes.Equal(pkt[0:8], []byte("OpusTags")) {
		return 0, false
	}
	vlen := binary.LittleEndian.Uint32(pkt[8:12])
	if uint64(12)+uint64(vlen)+4 > uint64(len(pkt)) {
		return 0, false
	}
	return binary.LittleEndian.Uint32(pkt[12+vlen : 16+vlen]), true
}

func inspectOggOpus(path string) (oggOpusInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return oggOpusInfo{}, err
	}
	defer f.Close()

	reader := newOggPageReader(f)
	head, err := reader.nextPacket()
	if err != nil || len(head) < 19 || !bytes.Equal(head[0:8], []byte("OpusHead")) {
		return oggOpusInfo{}, errNotOggOpus
	}
	tags, err := reader.nextPacket()
	if err != nil {
		return oggOpusInfo{}, errNotOggOpus
	}
	tagCount, ok := parseOpusTagsCount(tags)
	if !ok {
		return oggOpusInfo{}, errNotOggOpus
	}

	info := oggOpusInfo{
		IsOggOpus: true,
		Channels:  head[9],
		AllCode0:  true,
		TagCount:  tagCount,
	}
	for {
		pkt, err := reader.nextPacket()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return oggOpusInfo{}, err
		}
		if len(pkt) == 0 {
			info.AllCode0 = false
			continue
		}
		toc := pkt[0]
		cfg := toc >> 3
		code := toc & 0x03
		if cfg > info.MaxConfig {
			info.MaxConfig = cfg
		}
		if code != 0 {
			info.AllCode0 = false
		}
		if code == 3 {
			info.HasCode3 = true
		}
		info.AudioPackets++
	}
	return info, nil
}

func oggPacketSegments(packetLen int) int {
	return packetLen/255 + 1
}

func writeOggPage(w io.Writer, headerType byte, granule uint64, serial, seq uint32, packets [][]byte) error {
	totalSegs := 0
	totalData := 0
	for _, p := range packets {
		totalSegs += oggPacketSegments(len(p))
		totalData += len(p)
	}
	if totalSegs > oggMaxSegmentsPerPage {
		return fmt.Errorf("Ogg page segment overflow: %d", totalSegs)
	}
	page := make([]byte, oggPageHeaderSize+totalSegs+totalData)
	copy(page[0:4], "OggS")
	page[4] = 0
	page[5] = headerType
	binary.LittleEndian.PutUint64(page[6:14], granule)
	binary.LittleEndian.PutUint32(page[14:18], serial)
	binary.LittleEndian.PutUint32(page[18:22], seq)
	page[26] = byte(totalSegs)

	segIdx := oggPageHeaderSize
	dataIdx := oggPageHeaderSize + totalSegs
	for _, p := range packets {
		rem := len(p)
		for rem >= 255 {
			page[segIdx] = 255
			segIdx++
			rem -= 255
		}
		page[segIdx] = byte(rem)
		segIdx++
		copy(page[dataIdx:], p)
		dataIdx += len(p)
	}
	binary.LittleEndian.PutUint32(page[22:26], oggPageCRC(page))
	_, err := w.Write(page)
	return err
}

func appendOpusFrameLength(dst []byte, n int) []byte {
	if n < 252 {
		return append(dst, byte(n))
	}
	b0 := 252 + (n % 4)
	return append(dst, byte(b0), byte((n-b0)/4))
}

func buildCode3Packet(configStereo uint8, frames [][]byte) []byte {
	size := 2
	for i, f := range frames {
		if i < len(frames)-1 {
			if len(f) < 252 {
				size++
			} else {
				size += 2
			}
		}
		size += len(f)
	}
	pkt := make([]byte, 0, size)
	pkt = append(pkt, (configStereo<<2)|3, 0x80|byte(len(frames)))
	for i := 0; i < len(frames)-1; i++ {
		pkt = appendOpusFrameLength(pkt, len(frames[i]))
	}
	for _, f := range frames {
		pkt = append(pkt, f...)
	}
	return pkt
}

// repacketizeOggOpusToCode3 regroups a single-frame (TOC code 0) Ogg/Opus file
// into multi-frame (TOC code 3) packets with clean WhatsApp OpusTags so iOS
// WhatsApp plays the voice note.
func repacketizeOggOpusToCode3(ctx context.Context, src *mediaFile) (*mediaFile, error) {
	store, err := getMediaStore()
	if err != nil {
		return nil, err
	}
	rctx, cancel, err := outgoingMediaContext(ctx, audioTranscodeLimit)
	if err != nil {
		return nil, err
	}
	defer cancel()

	in, err := src.Open()
	if err != nil {
		return nil, err
	}
	defer in.Close()

	reader := newOggPageReader(in)
	head, err := reader.nextPacket()
	if err != nil || len(head) < 19 || !bytes.Equal(head[0:8], []byte("OpusHead")) {
		return nil, errNotOggOpus
	}
	tags, err := reader.nextPacket()
	if err != nil {
		return nil, errNotOggOpus
	}
	if _, ok := parseOpusTagsCount(tags); !ok {
		return nil, errNotOggOpus
	}
	preSkip := uint64(binary.LittleEndian.Uint16(head[10:12]))

	out, outFile, err := store.create("audio.ogg", voiceMime)
	if err != nil {
		return nil, err
	}
	bw := bufio.NewWriterSize(outFile, 32*1024)
	fail := func(err error) (*mediaFile, error) {
		outFile.Close()
		out.Close()
		return nil, err
	}

	if err := writeOggPage(bw, oggHeaderFlagBOS, 0, reader.serial, 0, [][]byte{head}); err != nil {
		return fail(err)
	}
	if err := writeOggPage(bw, 0x00, 0, reader.serial, 1, [][]byte{whatsappOpusTagsBody}); err != nil {
		return fail(err)
	}

	var (
		seq             uint32 = 2
		cumSamples      uint64
		prevPageGranule uint64
		pagePackets     [][]byte
		pageSegs        int
		pageGranule     uint64
		groupCS         uint8
		groupFrames     [][]byte
		groupSamples    uint64
		hasAudio        bool
	)

	flushPage := func(eos bool) error {
		if len(pagePackets) == 0 {
			return nil
		}
		g := pageGranule
		if eos && reader.hasEOS && reader.eosGranule > prevPageGranule && reader.eosGranule < g {
			g = reader.eosGranule
		}
		htype := byte(0x00)
		if eos {
			htype = oggHeaderFlagEOS
		}
		if err := writeOggPage(bw, htype, g, reader.serial, seq, pagePackets); err != nil {
			return err
		}
		seq++
		prevPageGranule = g
		pagePackets = pagePackets[:0]
		pageSegs = 0
		return nil
	}

	emitGroup := func() error {
		if len(groupFrames) == 0 {
			return nil
		}
		pkt := buildCode3Packet(groupCS, groupFrames)
		segs := oggPacketSegments(len(pkt))
		if len(pagePackets) > 0 && (len(pagePackets) >= oggMaxPacketsPerPage || pageSegs+segs > oggMaxSegmentsPerPage) {
			if err := flushPage(false); err != nil {
				return err
			}
		}
		cumSamples += groupSamples
		pagePackets = append(pagePackets, pkt)
		pageSegs += segs
		pageGranule = preSkip + cumSamples
		groupFrames = groupFrames[:0]
		groupSamples = 0
		return nil
	}

	for {
		if err := rctx.Err(); err != nil {
			return fail(err)
		}
		pkt, err := reader.nextPacket()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fail(err)
		}
		if len(pkt) < 1 || pkt[0]&0x03 != 0 {
			return fail(errNotCode0Opus)
		}
		frameData := pkt[1:]
		if len(frameData) > opusMaxFrameBytes {
			return fail(fmt.Errorf("Opus frame exceeds RFC 6716 length limit: %d", len(frameData)))
		}
		cs := pkt[0] >> 2
		samples := opusFrameSamples48k(pkt[0] >> 3)
		hasAudio = true

		if len(groupFrames) > 0 && (cs != groupCS || len(groupFrames) >= opusMaxCode3Frames || groupSamples+samples > opusMaxCode3Samples48k) {
			if err := emitGroup(); err != nil {
				return fail(err)
			}
		}
		if len(groupFrames) == 0 {
			groupCS = cs
		}
		groupFrames = append(groupFrames, frameData)
		groupSamples += samples
	}

	if !hasAudio {
		return fail(errNotOggOpus)
	}
	if err := emitGroup(); err != nil {
		return fail(err)
	}
	if err := flushPage(true); err != nil {
		return fail(err)
	}
	if err := bw.Flush(); err != nil {
		return fail(err)
	}
	if err := outFile.Close(); err != nil {
		out.Close()
		return nil, err
	}
	if err := out.refresh(); err != nil || out.Size == 0 {
		out.Close()
		return nil, errors.New("repacketization produced an empty file")
	}
	return out, nil
}
