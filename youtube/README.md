# youtube

A Go CLI that uploads videos to YouTube through its official API. It only
uploads: read YouTube with `yt-dlp`. Run from this directory:

```sh
go run . --help
go run . videos upload --video video.mp4 --thumbnail thumbnail.png --details youtube.txt --privacy public
go run . videos upload --video video.mp4 --thumbnail thumbnail.png --details youtube.txt --privacy public --publish --expect-sha256 PACKAGE_HASH
```

The first upload command is a preview: it checks the files, signs in and uploads
nothing. The second uploads the package whose hash the preview printed.

Requires Go 1.27.3 and macOS or Linux. `main.go` delegates to `internal/cli`; the
sign-in, resumable upload and upload records live in `internal/service`, with the
details file and its limits in `internal/domain`.

## Sign-in

`~/.secrets/ACCOUNT/youtube.env` holds an OAuth client and a refresh token with
the single scope `youtube.upload`:

```sh
YOUTUBE_CLIENT_ID=
YOUTUBE_CLIENT_SECRET=
YOUTUBE_REFRESH_TOKEN=
```

To add a channel, make such a file for it under a new account name and pass
`--account`. The scope can't read which channel it belongs to, so the CLI can't
check that before an upload; YouTube names the channel in its answer afterwards.

## Never twice

`~/.local/state/ACCOUNT/youtube/SHA256.json` is one video's record, named by its
contents. It gets the upload's address before the first byte is sent, and the
video's ID once YouTube has it all. The Python script this CLI replaced wrote the
same records, so the JSON names can't change.

If YouTube no longer knows an unfinished upload, the CLI stops: the video may be
up. Look in YouTube Studio, and delete the record only if the video isn't there.
