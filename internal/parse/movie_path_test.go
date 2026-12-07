// SPDX-License-Identifier: GPL-3.0

package parse

import (
	"context"
	"errors"
	"testing"
)

func TestMoviePathPrecedence(t *testing.T) {
	parser, err := NewParser(Options{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	dir := "The.Matrix.1999.1080p.BluRay.x264-GRP"

	fileFirst, err := parser.ParseMoviePath(ctx, dir, "The.Matrix.1999.720p.WEB-DL.x264-GRP.mkv")
	if err != nil || fileFirst.Movie == nil || fileFirst.Source != "file" {
		t.Fatalf("file-first = %+v, %v", fileFirst, err)
	}
	if fileFirst.Movie.Quality.Code != "webdl-720p" {
		t.Fatalf("file-first quality = %q", fileFirst.Movie.Quality.Code)
	}

	dirFile, err := parser.ParseMoviePath(ctx, dir, "123")
	if err != nil || dirFile.Movie == nil || dirFile.Source != "dir_file" {
		t.Fatalf("dir+file = %+v, %v", dirFile, err)
	}
	if len(dirFile.Movie.MovieTitles) == 0 || dirFile.Movie.MovieTitles[0] != "The Matrix" {
		t.Fatalf("dir+file title = %v", dirFile.Movie.MovieTitles)
	}
	if dirFile.Movie.Year != 1999 || dirFile.Movie.Quality.Code != "bluray-1080p" {
		t.Fatalf("dir+file facts = year %d quality %q", dirFile.Movie.Year, dirFile.Movie.Quality.Code)
	}

	// A file name that is not valid UTF-8 fails the first two attempts, while
	// the directory plus the file's extension still parses.
	dirExtension, err := parser.ParseMoviePath(ctx, dir, "\xff.mkv")
	if err != nil || dirExtension.Movie == nil || dirExtension.Source != "dir_extension" {
		t.Fatalf("dir+extension = %+v, %v", dirExtension, err)
	}
	if dirExtension.Movie.Year != 1999 || dirExtension.Movie.Quality.Code != "bluray-1080p" {
		t.Fatalf("dir+extension facts = year %d quality %q", dirExtension.Movie.Year, dirExtension.Movie.Quality.Code)
	}

	if _, err := parser.ParseMoviePath(ctx, "", "----"); err == nil {
		t.Fatal("an unparseable path returned a movie")
	} else {
		var reason *ReasonError
		if !errors.As(err, &reason) || reason.Reason.Code != codeTitleUnrecognized {
			t.Fatalf("unparseable path error = %v", err)
		}
	}
	// A nonempty directory whose every attempt fails still returns the reason.
	if _, err := parser.ParseMoviePath(ctx, "----", "----.mkv"); err == nil {
		t.Fatal("an unparseable nonempty directory returned a movie")
	} else {
		var reason *ReasonError
		if !errors.As(err, &reason) || reason.Reason.Code != codeTitleUnrecognized {
			t.Fatalf("nonempty unparseable path error = %v", err)
		}
	}
}
