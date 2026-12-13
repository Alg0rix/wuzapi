package main

import (
	"context"
	"time"

	"github.com/rs/zerolog/log"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

// altPNLookupTimeout bounds the LID-to-PN store lookup done before a message
// webhook is posted, so a slow store never delays event delivery for long.
const altPNLookupTimeout = 2 * time.Second

// fillMessageAltPNs fills the phone-number alternates of a message when
// WhatsApp only sent LID addresses.
//
// WhatsApp increasingly addresses senders by LID (xxx@lid). It usually sends
// the phone-number JID in SenderAlt / RecipientAlt, but not always. When it is
// missing, look it up in whatsmeow's own LID map so webhook consumers still get
// a phone number. Existing alternates are never overwritten, and an unknown
// LID leaves the message untouched.
//
//   - Sender is a LID and SenderAlt is empty: SenderAlt becomes the mapped PN.
//   - A 1:1 message sent by us to a LID chat with no RecipientAlt:
//     RecipientAlt becomes the chat's mapped PN.
func fillMessageAltPNs(ctx context.Context, lidStore messageLIDStore, src *types.MessageSource) {
	if lidStore == nil || src == nil {
		return
	}

	if src.Sender.Server == types.HiddenUserServer && src.SenderAlt.IsEmpty() {
		if pn, ok := lookupPNForLID(ctx, lidStore, src.Sender); ok {
			src.SenderAlt = pn
		}
	}

	if src.IsFromMe && !src.IsGroup && src.Chat.Server == types.HiddenUserServer && src.RecipientAlt.IsEmpty() {
		if pn, ok := lookupPNForLID(ctx, lidStore, src.Chat); ok {
			src.RecipientAlt = pn
		}
	}
}

func lookupPNForLID(ctx context.Context, lidStore messageLIDStore, lid types.JID) (types.JID, bool) {
	pn, err := lidStore.GetPNForLID(ctx, lid.ToNonAD())
	if err != nil {
		log.Debug().Err(err).Str("lid", lid.String()).Msg("LID-to-PN lookup failed for message webhook")
		return types.EmptyJID, false
	}
	if pn.IsEmpty() || pn.Server != types.DefaultUserServer {
		return types.EmptyJID, false
	}
	return pn.ToNonAD(), true
}

// fillMessageAltPNsFromClient runs fillMessageAltPNs against the client's
// whatsmeow LID store with a short timeout.
func fillMessageAltPNsFromClient(client *whatsmeow.Client, src *types.MessageSource) {
	if client == nil || client.Store == nil || client.Store.LIDs == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), altPNLookupTimeout)
	defer cancel()
	fillMessageAltPNs(ctx, client.Store.LIDs, src)
}
