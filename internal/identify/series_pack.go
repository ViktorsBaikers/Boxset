// SPDX-License-Identifier: GPL-3.0

package identify

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/parse"
)

// SeriesClaimsFromFilename derives one member's episode claims from the
// production series parser. It returns no claims for a name the parser cannot
// read as numbered episodes; the caller records that member as ambiguous or
// unassigned instead of guessing from file order.
func SeriesClaimsFromFilename(p *parse.Parser, filename string) ([]SeriesEpisodeClaim, string) {
	if p == nil {
		return nil, "parser_unavailable"
	}
	parsed, err := p.ParseTitle(context.Background(), filename, parse.KindSeries)
	if err != nil || parsed.Episode == nil {
		return nil, "title_unrecognized"
	}
	ep := parsed.Episode
	if len(ep.SeasonNumbers) == 0 || len(ep.EpisodeNumbers) == 0 {
		return nil, "title_unrecognized"
	}
	var claims []SeriesEpisodeClaim
	for _, n := range ep.EpisodeNumbers {
		claims = append(claims, SeriesEpisodeClaim{Season: ep.SeasonNumbers[0], Number: n})
	}
	return claims, ""
}

// SeriesPackMemberResult is one eligible member's publication outcome.
type SeriesPackMemberResult struct {
	Ordinal       int64
	Disposition   string // "published" or "held"
	Reason        string
	Destination   string
	ReceiptSHA256 string
	BytesWritten  uint64
	Mode          string
}

// SeriesPackProgress is the outcome of one independent pack pass.
type SeriesPackProgress struct {
	Results       []SeriesPackMemberResult
	PublishedKeys []SeriesEpisodeKey
	RemainingKeys []SeriesEpisodeKey // accepted keys still not published
	PlanSHA256    string
	InputSHA256   string
	SourceSHA256  string
	PolicySHA256  string
}

// PublishSeriesPack publishes every eligible member through the rooted
// fileplace protocol, independently: a held member, or one whose placement
// fails, never stops its eligible siblings and never widens scope. Held
// members are reported, not touched.
func PublishSeriesPack(ctx context.Context, plan SeriesPackPlan, placer *fileplace.Placer, roots *fileplace.Registry) (SeriesPackProgress, error) {
	if placer == nil || roots == nil {
		return SeriesPackProgress{}, fmt.Errorf("identify: series pack publisher is not composed")
	}
	progress := SeriesPackProgress{PlanSHA256: plan.PlanSHA256, InputSHA256: plan.InputSHA256, SourceSHA256: plan.SourceSHA256, PolicySHA256: plan.PolicySHA256}
	published := map[SeriesEpisodeKey]bool{}
	for _, mp := range plan.Members {
		res := SeriesPackMemberResult{Ordinal: mp.Member.Ordinal}
		if mp.Disposition != PackEligible {
			res.Disposition = "held"
			res.Reason = mp.Reason
			progress.Results = append(progress.Results, res)
			continue
		}
		dest, err := seriesPackDestination(ctx, plan, mp, roots)
		if err != nil {
			res.Disposition = "held"
			res.Reason = "destination_unavailable"
			progress.Results = append(progress.Results, res)
			continue
		}
		res.Destination = dest.RelativePath
		rootID := dest.RootID
		selection := &fileplace.SelectionBinding{SelectionID: plan.Policy.WorkID, SelectionRevision: plan.Policy.Revision}
		placed, err := placer.Place(ctx, fileplace.Request{
			WorkKind:  fileplace.WorkImport,
			Selection: selection,
			Source: fileplace.PathRef{
				RootID: rootID, RootRevision: dest.RootRevision,
				RelativePath: filepath.ToSlash(mp.Member.RelativePath),
			},
			Destination: fileplace.PathRef{
				RootID: rootID, RootRevision: dest.RootRevision, RelativePath: dest.RelativePath,
			},
			SourceIdentity: fileplace.FileIdentity{SizeBytes: mp.Member.SizeBytes, SHA256: mp.Member.SourceSHA256},
			Mode:           fileplace.ModeAuto,
		})
		if err != nil || placed.Transfer == nil {
			res.Disposition = "held"
			res.Reason = "place_failed"
			progress.Results = append(progress.Results, res)
			continue
		}
		// The transfer receipt must prove the exact planned source bytes.
		if mp.Member.SourceSHA256 != "" && placed.Transfer.Destination.SHA256 != mp.Member.SourceSHA256 {
			res.Disposition = "held"
			res.Reason = "place_failed"
			progress.Results = append(progress.Results, res)
			continue
		}
		res.Disposition = "published"
		res.Mode = placed.Transfer.Mode
		res.BytesWritten = placed.Transfer.BytesWritten
		res.ReceiptSHA256 = placed.Transfer.Destination.SHA256
		if placed.Publication != nil {
			res.ReceiptSHA256 = placed.Publication.SHA256
		}
		for _, k := range mp.Targets {
			published[k] = true
			progress.PublishedKeys = append(progress.PublishedKeys, k)
		}
		progress.Results = append(progress.Results, res)
	}
	sortKeys(progress.PublishedKeys)
	for _, k := range plan.Accepted {
		if !published[k] {
			progress.RemainingKeys = append(progress.RemainingKeys, k)
		}
	}
	return progress, nil
}

func seriesPackDestination(ctx context.Context, plan SeriesPackPlan, mp SeriesMemberPlan, roots *fileplace.Registry) (fileplace.Destination, error) {
	rootID, ok := roots.Default()
	if !ok {
		return fileplace.Destination{}, fmt.Errorf("identify: no default root")
	}
	_, rootRevision, ok := roots.Lookup(rootID)
	if !ok {
		return fileplace.Destination{}, fmt.Errorf("identify: root unavailable")
	}
	folder := seriesToken(plan.Policy.SeriesFolder)
	if folder == "" {
		return fileplace.Destination{}, fmt.Errorf("identify: series folder unavailable")
	}
	season := 0
	if len(mp.Targets) > 0 {
		season = mp.Targets[0].Season
	}
	titleFolder := folder + "/" + fmt.Sprintf("Season %02d", season)
	fileName := path.Base(filepath.ToSlash(mp.Member.Filename))
	if fileName == "." || fileName == "/" || fileName == "" {
		return fileplace.Destination{}, fmt.Errorf("identify: member filename unavailable")
	}
	namingRevision := plan.Policy.Revision
	if namingRevision <= 0 {
		namingRevision = 1
	}
	dest, err := roots.ResolveMovieDestination(ctx, rootID, rootRevision, titleFolder, fileName, namingRevision)
	if err != nil {
		return fileplace.Destination{}, err
	}
	if !fileplace.Inside(folder, dest.RelativePath) {
		return fileplace.Destination{}, fmt.Errorf("identify: destination escapes series folder")
	}
	return dest, nil
}

// seriesToken replaces path separators and control/Windows-invalid bytes in
// one accepted title token; the result stays one path component.
func seriesToken(value string) string {
	var b strings.Builder
	for _, r := range value {
		if r == '/' || r == '\\' || r == 0 || r < 0x20 || r == 0x7f || strings.ContainsRune(`<>:"|?*`, r) {
			b.WriteByte('_')
		} else {
			b.WriteRune(r)
		}
	}
	return strings.Trim(b.String(), ". ")
}
