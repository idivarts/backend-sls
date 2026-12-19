package heygen

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Sound kinds, as the endpoint enumerates them.
const (
	SoundKindMusic   = "music"
	SoundKindEffects = "sound_effects"

	// defaultMinScore is HeyGen's own: tracks scoring below it are omitted.
	// Not lowered globally — it is their relevance model and re-tuning someone
	// else's threshold from the outside tends to trade silence for noise.
	// SearchSounds handles the silence case explicitly instead; see below.
	defaultMinScore  = 0.7
	broadenMinScore  = 0.35
	maxSoundsLimit   = 50
	defaultSoundsLim = 20
)

// Sound is one track or effect in the catalogue.
type Sound struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	AudioURL    string  `json:"audioUrl"`
	DurationS   float64 `json:"durationS,omitempty"`
	Score       float64 `json:"score"`
	Kind        string  `json:"kind"`

	// PeakOffsetS is, for a sound effect, the seconds from the clip's start to
	// its loudest point — which is where it has to land on the timeline for the
	// hit to read against the cut, rather than the clip's own start.
	PeakOffsetS float64 `json:"peakOffsetS,omitempty"`
	// Placement is "hit", "riser" or "bed" for an effect; empty for music.
	Placement string `json:"placement,omitempty"`
}

// SoundResults is one page.
type SoundResults struct {
	Sounds    []Sound `json:"sounds"`
	HasMore   bool    `json:"hasMore"`
	NextToken string  `json:"nextToken,omitempty"`
	// Broadened reports that the first search found nothing and the threshold
	// was relaxed to produce these. The UI should say so rather than present
	// loose matches as if they were close ones.
	Broadened bool `json:"broadened,omitempty"`
}

// SoundSearch is the query.
//
// Query is REQUIRED and the endpoint 400s without it — there is no "list the
// catalogue" call, so a picker cannot open on a default shelf. It has to ask
// for something, or seed itself with a suggestion.
type SoundSearch struct {
	Query string
	// Kind is SoundKindMusic (the endpoint's default) or SoundKindEffects.
	Kind string
	// Limit is 1..50; 0 means defaultSoundsLim.
	Limit int
	// Token continues a previous page, from NextToken.
	Token string
	// MinScore overrides the threshold. 0 means HeyGen's default.
	MinScore float64
}

type soundsResponse struct {
	Data []struct {
		ID          string   `json:"id"`
		Name        string   `json:"name"`
		Description string   `json:"description"`
		AudioURL    string   `json:"audio_url"`
		Duration    *float64 `json:"duration"`
		PeakOffset  *float64 `json:"peak_offset"`
		Placement   *string  `json:"placement"`
		Score       float64  `json:"score"`
		Type        string   `json:"type"`
	} `json:"data"`
	HasMore   bool    `json:"has_more"`
	NextToken *string `json:"next_token"`
}

// SearchSounds searches HeyGen's music or sound-effect catalogue.
//
// ── Search, not generation ──────────────────────────────────────────────────
// HeyGen has no endpoint that GENERATES music or an effect. This searches a
// library, which is why it is the default for both: a catalogue lookup is
// instant and costs nothing per use, where a generation bills every time.
// ElevenLabs still generates, for when the user explicitly asks for something
// the catalogue does not have.
//
// ⚠️ The audio_url on every result is pre-signed and short-lived — the docs say
// plainly not to cache it. It is fine to hand to a player for a preview; it is
// NOT a URL to file in a library row. Anything the brand keeps must be
// downloaded while the link is good, the way generated speech is.
func SearchSounds(ctx context.Context, s SoundSearch) (*SoundResults, error) {
	if strings.TrimSpace(s.Query) == "" {
		return nil, fmt.Errorf("heygen: query is required")
	}

	res, err := searchSoundsOnce(ctx, s, s.MinScore)
	if err != nil {
		return nil, err
	}

	// A threshold of 0.7 is strict enough that an ordinary search ("sad piano")
	// can come back empty against a catalogue that holds the thing. An empty
	// shelf reads to the user as "there is no such music", which is a different
	// and wrong claim. So when the strict pass finds nothing, try once more,
	// loosely, and SAY that is what happened.
	if len(res.Sounds) == 0 && s.MinScore == 0 && s.Token == "" {
		loose, err := searchSoundsOnce(ctx, s, broadenMinScore)
		if err == nil && len(loose.Sounds) > 0 {
			loose.Broadened = true
			return loose, nil
		}
	}
	return res, nil
}

func searchSoundsOnce(ctx context.Context, s SoundSearch, minScore float64) (*SoundResults, error) {
	key := APIKey()
	if key == "" {
		return nil, fmt.Errorf("HEYGEN_API_KEY is not set")
	}

	limit := s.Limit
	if limit <= 0 {
		limit = defaultSoundsLim
	}
	if limit > maxSoundsLimit {
		limit = maxSoundsLimit
	}

	q := url.Values{}
	q.Set("query", s.Query)
	q.Set("limit", strconv.Itoa(limit))
	if s.Kind == SoundKindEffects {
		q.Set("type", SoundKindEffects)
	} else if s.Kind != "" {
		q.Set("type", SoundKindMusic)
	}
	if s.Token != "" {
		q.Set("token", s.Token)
	}
	if minScore > 0 {
		q.Set("min_score", strconv.FormatFloat(minScore, 'f', 2, 64))
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/v3/audio/sounds?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("x-api-key", key)

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("heygen sounds: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("heygen sounds: status %d: %s", resp.StatusCode, truncate(string(raw), 300))
	}

	var parsed soundsResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("heygen sounds: could not read response: %w", err)
	}

	out := &SoundResults{HasMore: parsed.HasMore, Sounds: make([]Sound, 0, len(parsed.Data))}
	if parsed.NextToken != nil {
		out.NextToken = *parsed.NextToken
	}
	for _, d := range parsed.Data {
		snd := Sound{
			ID: d.ID, Name: d.Name, Description: d.Description,
			AudioURL: d.AudioURL, Score: d.Score, Kind: d.Type,
		}
		if d.Duration != nil {
			snd.DurationS = *d.Duration
		}
		if d.PeakOffset != nil {
			snd.PeakOffsetS = *d.PeakOffset
		}
		if d.Placement != nil {
			snd.Placement = *d.Placement
		}
		out.Sounds = append(out.Sounds, snd)
	}
	return out, nil
}
