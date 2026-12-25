package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"os/exec"
	"testing"
)

func buildSyntheticOggOpus(t *testing.T, channels uint8, preSkip uint16, extraTags []string, audioPackets [][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	head := make([]byte, 19)
	copy(head[0:8], "OpusHead")
	head[8] = 1
	head[9] = channels
	binary.LittleEndian.PutUint16(head[10:12], preSkip)
	binary.LittleEndian.PutUint32(head[12:16], 16000)

	var tags bytes.Buffer
	tags.WriteString("OpusTags")
	vendor := "Lavf61.7.103"
	_ = binary.Write(&tags, binary.LittleEndian, uint32(len(vendor)))
	tags.WriteString(vendor)
	_ = binary.Write(&tags, binary.LittleEndian, uint32(len(extraTags)))
	for _, tag := range extraTags {
		_ = binary.Write(&tags, binary.LittleEndian, uint32(len(tag)))
		tags.WriteString(tag)
	}

	const serial = uint32(0x11223344)
	if err := writeOggPage(&buf, oggHeaderFlagBOS, 0, serial, 0, [][]byte{head}); err != nil {
		t.Fatal(err)
	}
	if err := writeOggPage(&buf, 0x00, 0, serial, 1, [][]byte{tags.Bytes()}); err != nil {
		t.Fatal(err)
	}
	granule := uint64(preSkip)
	for i, pkt := range audioPackets {
		granule += opusFrameSamples48k(pkt[0] >> 3)
		htype := byte(0x00)
		if i == len(audioPackets)-1 {
			htype = oggHeaderFlagEOS
		}
		if err := writeOggPage(&buf, htype, granule, serial, uint32(2+i), [][]byte{pkt}); err != nil {
			t.Fatal(err)
		}
	}
	return buf.Bytes()
}

func TestRepacketizeOggOpusToCode3(t *testing.T) {
	// 13 code-0 SILK WB 20ms frames (config 9 -> TOC 0x48): expect groups of 6, 6, 1.
	frames := make([][]byte, 13)
	for i := range frames {
		payload := bytes.Repeat([]byte{byte(0x20 + i)}, 40+i)
		frames[i] = append([]byte{9 << 3}, payload...)
	}
	raw := buildSyntheticOggOpus(t, 1, 312, []string{"major_brand=M4A ", "iTunSMPB=0"}, frames)
	src := testMedia(t, raw)

	info, err := inspectOggOpus(src.Path)
	if err != nil {
		t.Fatal(err)
	}
	if info.isNativeVoiceCompatible() || !info.canRepacketizeLosslessly() {
		t.Fatalf("unexpected source classification: %+v", info)
	}

	out, err := repacketizeOggOpusToCode3(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()

	outInfo, err := inspectOggOpus(out.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !outInfo.isNativeVoiceCompatible() {
		t.Fatalf("repacketized output not native-compatible: %+v", outInfo)
	}
	if outInfo.AudioPackets != 3 {
		t.Fatalf("audio packets = %d, want 3 (6+6+1)", outInfo.AudioPackets)
	}
	if outInfo.TagCount != 0 {
		t.Fatalf("tag count = %d, want 0", outInfo.TagCount)
	}

	// Verify vendor string is "WhatsApp" and TOC code is 3 on every packet.
	f, err := os.Open(out.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	reader := newOggPageReader(f)
	_, _ = reader.nextPacket() // OpusHead
	tags, err := reader.nextPacket()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(tags, whatsappOpusTagsBody) {
		t.Fatalf("OpusTags mismatch: got %q", tags)
	}
	wantCounts := []byte{6, 6, 1}
	for idx, wantCount := range wantCounts {
		pkt, err := reader.nextPacket()
		if err != nil {
			t.Fatalf("packet %d: %v", idx, err)
		}
		if pkt[0] != (9<<3)|3 {
			t.Fatalf("packet %d TOC = 0x%02x, want 0x%02x", idx, pkt[0], (9<<3)|3)
		}
		if pkt[1] != 0x80|wantCount {
			t.Fatalf("packet %d frame count byte = 0x%02x, want 0x%02x", idx, pkt[1], 0x80|wantCount)
		}
	}
	if _, err := reader.nextPacket(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected EOF after 3 packets, got %v", err)
	}
}

func TestRepacketizeSplitsOnConfigChangeAndLargeFrameLength(t *testing.T) {
	// Mix config 9 (SILK WB) and config 13 (Hybrid SWB), plus a >=252-byte frame
	// to exercise RFC 6716 two-byte frame length encoding.
	bigFrame := append([]byte{9 << 3}, bytes.Repeat([]byte{0xaa}, 300)...)
	smallFrame := append([]byte{9 << 3}, bytes.Repeat([]byte{0xbb}, 50)...)
	swbFrame := append([]byte{13 << 3}, bytes.Repeat([]byte{0xcc}, 60)...)

	raw := buildSyntheticOggOpus(t, 1, 312, nil, [][]byte{bigFrame, smallFrame, swbFrame})
	out, err := repacketizeOggOpusToCode3(context.Background(), testMedia(t, raw))
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()

	f, err := os.Open(out.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	reader := newOggPageReader(f)
	_, _ = reader.nextPacket()
	_, _ = reader.nextPacket()

	p0, err := reader.nextPacket()
	if err != nil {
		t.Fatal(err)
	}
	// p0: TOC (9<<3)|3, fc 0x82, two-byte length for 300 (b0=252, b1=12), then 300+50 bytes.
	if p0[0] != (9<<3)|3 || p0[1] != 0x82 || p0[2] != 252 || p0[3] != 12 || len(p0) != 4+350 {
		t.Fatalf("unexpected p0 layout: hdr=%x len=%d", p0[:4], len(p0))
	}
	p1, err := reader.nextPacket()
	if err != nil {
		t.Fatal(err)
	}
	if p1[0] != (13<<3)|3 || p1[1] != 0x81 || len(p1) != 2+60 {
		t.Fatalf("unexpected p1 layout: hdr=%x len=%d", p1[:2], len(p1))
	}
}

func TestPrepareAudioLosslessRepacketizes16kCode0WithoutTranscode(t *testing.T) {
	requireFFmpeg(t)
	ctx := context.Background()
	ogg16k := generated(t, "voice16k.ogg", "-f", "lavfi", "-i", "sine=frequency=440:duration=2",
		"-ac", "1", "-ar", "16000", "-c:a", "libopus", "-b:a", "20k", "-application", "voip", "-frame_duration", "20", "-f", "ogg")

	origTranscode := transcodeOutgoingMedia
	transcodeCalled := false
	transcodeOutgoingMedia = func(ctx context.Context, src *mediaFile, kind string) (*mediaFile, error) {
		transcodeCalled = true
		return origTranscode(ctx, src, kind)
	}
	t.Cleanup(func() { transcodeOutgoingMedia = origTranscode })

	got, err := prepareOutgoingAudio(ctx, ogg16k, true, true)
	if err != nil || got.Media == nil || !got.Converted {
		t.Fatalf("16kHz code-0 ogg must be repacketized: %+v %v", got, err)
	}
	defer got.Media.Close()
	if transcodeCalled {
		t.Fatal("16kHz mono code-0 ogg should repacketize losslessly without calling ffmpeg transcode")
	}

	// Verify FFmpeg decodes the repacketized Ogg/Opus cleanly with zero errors.
	cmd := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-i", got.Media.Path, "-f", "null", "-")
	if out, err := cmd.CombinedOutput(); err != nil || len(out) > 0 {
		t.Fatalf("ffmpeg failed to decode repacketized voice note: %v %s", err, out)
	}
}
