# ADR-0195: Image tools in the file manager

- Status: accepted
- Date: 2026-12-27
- Feature: USR-FILE-09 (P5)

## Context

Customers want to shrink photos before putting them on a site, turn PNGs into JPEGs, and make thumbnails, without a desktop
program. The file manager's work is done by xcp-userd, as the account (ADR-0009).

## Decision

- A file operation, `image`, in xcp-userd: `{paths, folder, width, height, format, quality}`. It works on JPEG, PNG and GIF,
  with Go's standard library only. No ImageMagick, no new dependency.
- Each image is fitted into the width x height box, its shape kept. 0 leaves a side free. An image is never made larger.
  Shrinking averages the pixels each new pixel covers, which is enough for photos and thumbnails.
- `format` is jpeg, png, gif, or empty for the original's. A JPEG has no transparency, so transparent parts become white. A GIF
  keeps only its first frame.
- Results go in `folder` (made if missing), or beside each original. Beside the original and in the same format, the name gets
  `-<width>x<height>`. Nothing is ever replaced: an existing file stops the operation, as other file operations do.
- Limits: 200 images per call, 10000 pixels a side, 40 million pixels per image (checked from the header before decoding).
- The file manager shows "Resize or convert" and "Thumbnails" (150 x 150 into `thumbnails/`) when images are selected.

## Consequences

- No WebP. The Go standard library can neither read nor write it. Adding it would need golang.org/x/image to read and cgo to
  write.
- Animated GIFs lose their animation when resized.
- A large batch runs within one request. 200 big photos can take a while, and the browser waits.
