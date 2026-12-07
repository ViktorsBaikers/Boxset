// SPDX-License-Identifier: GPL-3.0

package parse

import "context"

// MoviePath is the result of ParseMoviePath: the parsed movie title and the
// name form that produced it. Source is "file", "dir_file" or "dir_extension".
type MoviePath struct {
	Movie  *MovieInfo
	Source string
}

// ParseMoviePath parses one movie file path in the recorded precedence order:
// the file name as a folder-style title, then the directory and file name
// joined by one space, then the directory with the file's extension. The same
// one-budget title parser runs every attempt; a failed attempt releases no
// partial value. On success exactly one MovieInfo is returned.
func (p *Parser) ParseMoviePath(ctx context.Context, dir, file string) (MoviePath, error) {
	attempts := []struct {
		source string
		name   string
	}{
		{"file", file},
		{"dir_file", dir + " " + file},
		{"dir_extension", dir + pathExtension(file)},
	}
	var last error
	for _, attempt := range attempts {
		if attempt.name == "" {
			continue
		}
		parsed, err := p.ParseDirTitle(ctx, attempt.name, KindMovie)
		if err != nil {
			last = err
			continue
		}
		if parsed.Movie == nil {
			last = newReasonError(codeTitleUnrecognized, nil)
			continue
		}
		return MoviePath{Movie: parsed.Movie, Source: attempt.source}, nil
	}
	if last == nil {
		last = newReasonError(codeTitleUnrecognized, nil)
	}
	return MoviePath{}, last
}
