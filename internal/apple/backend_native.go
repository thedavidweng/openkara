//go:build !js

package apple

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	amcore "github.com/SyngUp/amcore-hiro-go"
	"github.com/SyngUp/amcore-hiro-go/amsdk"
	"github.com/SyngUp/amcore-hiro-go/playback"

	"github.com/thedavidweng/openkara/internal/model"
	"github.com/thedavidweng/openkara/internal/nativemedia"
)

// streamCopyChunk is the production granularity of decrypted media into the
// progressive reader.
const streamCopyChunk = 128 * 1024

// playbackKind maps the reference kind to the resolver's. Library songs keep
// their "i." identity: the resolver pairs them with the catalog song when
// Apple knows one and otherwise tries the unencrypted upload path.
func playbackKind(kind mediaKind) playback.Kind {
	switch kind {
	case kindLibrary:
		return playback.KindLibrary
	case kindUpload:
		return playback.KindUpload
	default:
		return playback.KindCatalog
	}
}

// qualityFor applies the product default: member audio plays and imports in
// high AAC unless the caller asked for another tier.
func qualityFor(requested string) string {
	if requested == "" {
		return "high"
	}
	return requested
}

// accountFor chooses the native account for one open. A request naming a
// stored account keeps it; anything else falls back to the default account,
// because catalog member audio only needs one subscribed account and the
// plugin cannot know native account identities.
func (p *Provider) accountFor(requested string) (string, error) {
	accounts := p.Accounts()
	if len(accounts) == 0 {
		return "", nativemedia.Refuse(model.ImportRefusalSignInRequired, "Sign in with an Apple account in Settings to play Apple Music member audio.")
	}
	if requested != "" {
		for _, account := range accounts {
			if account.ID == requested {
				if !account.Ready {
					return "", nativemedia.Refuse(model.ImportRefusalSignInRequired, "This Apple account needs to sign in again.")
				}
				return requested, nil
			}
		}
	}
	if def := p.defaultAccountID(); def != "" {
		return def, nil
	}
	return accounts[0].ID, nil
}

// refuseResolution maps amcore and playback failures to typed media refusals.
func refuseResolution(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, amcore.ErrNoAccount), errors.Is(err, amcore.ErrAccountNotFound):
		return nativemedia.Refuse(model.ImportRefusalSignInRequired, "Sign in with an Apple account in Settings to play Apple Music member audio.")
	case errors.Is(err, amcore.ErrSessionExpired), errors.Is(err, amcore.ErrReauthRequired), errors.Is(err, amcore.ErrUnauthorized):
		return nativemedia.Refuse(model.ImportRefusalSignInRequired, "This Apple account needs to sign in again.")
	case errors.Is(err, amcore.ErrSubscriptionInactive):
		return nativemedia.Refuse(model.ImportRefusalEntitlementUnavailable, "This Apple account has no active Apple Music subscription.")
	case errors.Is(err, amcore.ErrDeviceLimitReached):
		return nativemedia.Refuse(model.ImportRefusalEntitlementUnavailable, "This Apple account reached Apple's device limit. Remove a device in the account settings.")
	case errors.Is(err, amcore.ErrRegionalUnavailable), playback.InRegionError(err):
		return nativemedia.Refuse(model.ImportRefusalRegionUnavailable, "This song is not available in the account's storefront.")
	}
	switch playback.CodeOf(err) {
	case "signIn":
		return nativemedia.Refuse(model.ImportRefusalSignInRequired, "This Apple account needs to sign in again.")
	case "setup":
		return nativemedia.Refuse(model.ImportRefusalEntitlementUnavailable, "This Apple account cannot play Apple Music member audio.")
	case "unsupported":
		return nativemedia.Refuse(model.ImportRefusalUnsupportedCodec, "OpenKara cannot decode this song's audio format yet.")
	}
	d := playback.Diagnose(err)
	switch {
	case d.Region:
		return nativemedia.Refuse(model.ImportRefusalRegionUnavailable, "This song is not available in the account's storefront.")
	case d.Code == "signIn":
		return nativemedia.Refuse(model.ImportRefusalSignInRequired, "This Apple account needs to sign in again.")
	case d.Code == "setup":
		return nativemedia.Refuse(model.ImportRefusalEntitlementUnavailable, "This Apple account cannot play Apple Music member audio.")
	case d.Code == "unsupported":
		return nativemedia.Refuse(model.ImportRefusalUnsupportedCodec, "OpenKara cannot decode this song's audio format yet.")
	}
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "no active subscription") || strings.Contains(lower, "failuretype=3063") {
		return nativemedia.Refuse(model.ImportRefusalEntitlementUnavailable, "This Apple account has no active Apple Music subscription.")
	}
	return err
}

// Open resolves one media reference and streams the decrypted audio into a
// progressive random-access object. Resolution is eager so entitlements and
// regional failures surface as typed refusals before playback starts; the
// transfer itself produces into the object while it is consumed.
func (p *Provider) Open(ctx context.Context, req nativemedia.OpenRequest) (nativemedia.Object, error) {
	if err := p.checkOpen(); err != nil {
		return nil, err
	}
	kind, id, err := parseRef(req.Ref)
	if err != nil {
		return nil, err
	}
	account, err := p.accountFor(req.AccountID)
	if err != nil {
		return nil, err
	}

	resolveCtx := amcore.WithAccount(ctx, account)
	stream, err := p.client.Resolve(resolveCtx, playback.Request{
		ID:      id,
		Kind:    playbackKind(kind),
		Quality: qualityFor(req.Quality),
	})
	if err != nil {
		return nil, refuseResolution(err)
	}
	if stream == nil || (stream.Open == nil && stream.URL == "") {
		return nil, nativemedia.Refuse(model.ImportRefusalUnavailable, "Apple Music returned no playable audio for this song.")
	}

	codec := codecName(stream.Codec)
	if codec != "" && !decodableCodec(codec) {
		return nil, nativemedia.Refuse(model.ImportRefusalUnsupportedCodec, "OpenKara cannot decode this song's audio format yet.")
	}
	contentType, extension, container := containerFor(stream.Type)
	meta := nativemedia.Meta{
		ContentType:   contentType,
		FileExtension: extension,
		Container:     container,
		Codec:         codec,
		Quality:       stream.Quality,
		DurationMS:    uint64(stream.Duration.Milliseconds()),
		SizeBytes:     stream.Size,
	}
	if meta.SizeBytes <= 0 {
		meta.SizeBytes = -1
	}

	produce := func(produceCtx context.Context, write func([]byte) error) error {
		resp, err := openStream(produceCtx, p.client, stream)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
			return fmt.Errorf("apple: stream answered %s", resp.Status)
		}
		buf := make([]byte, streamCopyChunk)
		for {
			n, readErr := resp.Body.Read(buf)
			if n > 0 {
				if err := write(buf[:n]); err != nil {
					return err
				}
			}
			if readErr == io.EOF {
				return nil
			}
			if readErr != nil {
				return readErr
			}
		}
	}

	return nativemedia.NewProgressiveReader(ctx, nativemedia.ProgressiveOptions{Meta: meta}, produce)
}

// codecName normalizes the resolver's codec names for the host's allowlist.
func codecName(codec string) string {
	switch strings.ToLower(strings.TrimSpace(codec)) {
	case "aac", "aac-lc", "mp4a":
		return "aac"
	default:
		return strings.ToLower(codec)
	}
}

// decodableCodec is the fail-closed allowlist of what the host decoder reads.
// HE-AAC ("he"), EC-3 and the Atmos renderings never pass: resolving them
// would only fail deep in the decode pipeline with a worse error.
func decodableCodec(codec string) bool {
	switch codec {
	case "aac", "aac-lc", "alac", "mp3", "flac", "wav", "aiff", "vorbis", "opus":
		return true
	}
	return false
}

// containerFor maps the resolver's stream type to the media metadata the host
// imports and decodes with. FairPlay member audio is always refragmented MP4;
// uploads keep their original format.
func containerFor(typ string) (contentType, extension, container string) {
	switch strings.ToLower(strings.TrimSpace(typ)) {
	case "mp3":
		return "audio/mpeg", "mp3", ""
	case "flac":
		return "audio/flac", "flac", ""
	case "wav":
		return "audio/wav", "wav", ""
	case "aif", "aiff":
		return "audio/aiff", "aiff", ""
	default:
		return "audio/mp4", "m4a", "mp4"
	}
}

// openStream opens the resolved stream. Resolver-provided openers (uploaded
// assets) take precedence; member audio is served by the session's in-process
// helper through the client's routing transport.
func openStream(ctx context.Context, client *amsdk.Client, stream *playback.Stream) (*http.Response, error) {
	if stream.Open != nil {
		return stream.Open(ctx, http.Header{})
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, stream.URL, nil)
	if err != nil {
		return nil, err
	}
	for key, values := range stream.Headers {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}
	return client.HTTPClient().Do(req)
}
