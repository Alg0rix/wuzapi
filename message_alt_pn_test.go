package main

import (
	"context"
	"errors"
	"testing"

	"go.mau.fi/whatsmeow/types"
)

func TestFillMessageAltPNs(t *testing.T) {
	ctx := context.Background()
	knownLID := "162182343999615"
	knownPN := types.NewJID("6281234567890", types.DefaultUserServer)
	store := &fakeMessageLIDStore{
		pnForLID: map[string]types.JID{knownLID: knownPN},
	}
	lid := types.NewJID(knownLID, types.HiddenUserServer)
	lidDevice := types.NewADJID(knownLID, 0, 46)
	lidDevice.Server = types.HiddenUserServer
	unknownLID := types.NewJID("999999999999999", types.HiddenUserServer)
	group := types.NewJID("120363000000000000", types.GroupServer)
	existingPN := types.NewJID("6289999999999", types.DefaultUserServer)

	tests := []struct {
		name             string
		src              types.MessageSource
		wantSenderAlt    types.JID
		wantRecipientAlt types.JID
	}{
		{
			name:          "LID-only DM sender gets PN",
			src:           types.MessageSource{Chat: lid, Sender: lid},
			wantSenderAlt: knownPN,
		},
		{
			name:          "device-qualified LID sender gets bare PN",
			src:           types.MessageSource{Chat: lid, Sender: lidDevice},
			wantSenderAlt: knownPN,
		},
		{
			name:          "LID-only group sender gets PN",
			src:           types.MessageSource{Chat: group, Sender: lid, IsGroup: true},
			wantSenderAlt: knownPN,
		},
		{
			name:          "existing SenderAlt is kept",
			src:           types.MessageSource{Chat: lid, Sender: lid, SenderAlt: existingPN},
			wantSenderAlt: existingPN,
		},
		{
			name: "PN sender is untouched",
			src:  types.MessageSource{Chat: existingPN, Sender: existingPN},
		},
		{
			name: "unknown LID is untouched",
			src:  types.MessageSource{Chat: unknownLID, Sender: unknownLID},
		},
		{
			name:             "own DM to LID chat gets RecipientAlt",
			src:              types.MessageSource{Chat: lid, Sender: existingPN, IsFromMe: true},
			wantRecipientAlt: knownPN,
		},
		{
			name: "own group message never sets RecipientAlt",
			src:  types.MessageSource{Chat: group, Sender: existingPN, IsFromMe: true, IsGroup: true},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			src := tc.src
			fillMessageAltPNs(ctx, store, &src)
			if src.SenderAlt != tc.wantSenderAlt {
				t.Fatalf("SenderAlt = %v, want %v", src.SenderAlt, tc.wantSenderAlt)
			}
			if src.RecipientAlt != tc.wantRecipientAlt {
				t.Fatalf("RecipientAlt = %v, want %v", src.RecipientAlt, tc.wantRecipientAlt)
			}
		})
	}
}

func TestFillMessageAltPNsStoreErrorLeavesMessage(t *testing.T) {
	lid := types.NewJID("162182343999615", types.HiddenUserServer)
	src := types.MessageSource{Chat: lid, Sender: lid}
	fillMessageAltPNs(context.Background(), &fakeMessageLIDStore{err: errors.New("db down")}, &src)
	if !src.SenderAlt.IsEmpty() {
		t.Fatalf("SenderAlt = %v, want empty", src.SenderAlt)
	}
}

func TestFillMessageAltPNsNilStore(t *testing.T) {
	lid := types.NewJID("162182343999615", types.HiddenUserServer)
	src := types.MessageSource{Chat: lid, Sender: lid}
	fillMessageAltPNs(context.Background(), nil, &src)
	if !src.SenderAlt.IsEmpty() {
		t.Fatalf("SenderAlt = %v, want empty", src.SenderAlt)
	}
}
