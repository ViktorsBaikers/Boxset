// SPDX-License-Identifier: GPL-3.0

package naming

import (
	"fmt"

	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/parse"
)

// Series file/folder fields name the two series destination components in
// rendering refusals. There is no user series template yet; the fallback
// below is the whole series naming rule.
const (
	SeriesFile   MovieField = "series.file"
	SeriesFolder MovieField = "series.folder"
)

// SeriesWaitReason is the durable member reason recorded when the explicit
// title wait retains an assigned candidate (see the series_import_member
// rows). It fits the 64-byte reason bound and never discards the target.
const SeriesWaitReason = "waiting_for_title"

// SeriesInput is the resolved naming evidence for one assigned series
// episode. SeriesTitle is canonical identity, not descriptive metadata:
// an unknown or conflicting series title refuses rather than inventing a
// folder. EpisodeTitle is descriptive only; its absence never blocks the
// default fallback.
type SeriesInput struct {
	SeriesTitle  metadata.Fact[string]
	EpisodeTitle metadata.Fact[string]
	Season       int
	Number       int
}

// SeriesDecision is the naming outcome for one assigned episode. Publish
// carries the rooted destination folder (series component plus its season
// folder) and the extensionless file stem. Wait instead retains the
// assigned candidate under the explicit title-wait policy. Fallback marks
// publication from canonical coordinates alone because no truthful
// descriptive episode title was available.
type SeriesDecision struct {
	Publish  bool
	Wait     bool
	Fallback bool
	Folder   string
	File     string
	Reason   parse.Reason
}

// SeriesNamingDecision renders the metadata-independent series fallback
// from the canonical assignment evidence only (series title plus
// season/episode coordinates). A descriptive episode title is never
// required and never woven into the destination, so a title that arrives
// late is cosmetic: it changes no path, triggers no rename and needs no
// new grab. Under the explicit wait policy (NamingConfig.WaitForTitle) a
// missing or conflicting descriptive title retains the candidate with
// SeriesWaitReason instead of publishing.
func SeriesNamingDecision(cfg NamingConfig, in SeriesInput) (SeriesDecision, error) {
	if in.Season < 0 || in.Number < 1 {
		return SeriesDecision{}, &Error{Code: "naming_input_invalid", Field: SeriesFile, Offset: -1, Reason: parse.Reason{Code: "naming_invalid"}}
	}
	if err := requireFact(SeriesFolder, in.SeriesTitle.State); err != nil {
		return SeriesDecision{}, err
	}
	if in.SeriesTitle.Value == "" {
		return SeriesDecision{}, &Error{Code: "naming_fact_invalid", Field: SeriesFolder, Offset: -1}
	}
	hasTitle := in.EpisodeTitle.State == metadata.FactKnown && in.EpisodeTitle.Value != ""
	if cfg.WaitForTitle && !hasTitle {
		return SeriesDecision{
			Wait:   true,
			Reason: parse.Reason{Code: SeriesWaitReason},
		}, nil
	}
	series, err := finishComponent(SeriesFolder, sanitizeToken(in.SeriesTitle.Value))
	if err != nil {
		return SeriesDecision{}, err
	}
	file, err := finishComponent(SeriesFile, fmt.Sprintf("S%02dE%02d", in.Season, in.Number))
	if err != nil {
		return SeriesDecision{}, err
	}
	return SeriesDecision{
		Publish:  true,
		Fallback: !hasTitle,
		Folder:   series + fmt.Sprintf("/Season %02d", in.Season),
		File:     file,
	}, nil
}
