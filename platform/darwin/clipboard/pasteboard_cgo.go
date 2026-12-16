//go:build darwin && cgo

package clipboard

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework AppKit -framework ImageIO

#import <AppKit/AppKit.h>
#import <ImageIO/ImageIO.h>
#include <stdlib.h>
#include <string.h>

// Limits of one pasteboard read, the same ones the pipeline applies to a value
// and to images.
enum {
	uc_max_value_bytes = 64 * 1024 * 1024,
	uc_max_image_bytes = 64 * 1024 * 1024,
	uc_max_image_side = 8192,
	uc_max_image_pixels = 24 * 1024 * 1024,
};

// uc_snapshot carries one pasteboard read. Buffers are allocated with malloc
// and released by the caller with uc_snapshot_free.
typedef struct {
	int sensitive;
	int owned;
	int screenshot;
	void *plain;
	size_t plain_len;
	void *html;
	size_t html_len;
	void *png;
	size_t png_len;
	char **paths;
	size_t files;
} uc_snapshot;

static void *uc_copy(const void *src, size_t len) {
	if (src == NULL || len == 0) {
		return NULL;
	}
	void *dst = malloc(len);
	if (dst == NULL) {
		return NULL;
	}
	memcpy(dst, src, len);
	return dst;
}

// uc_has_type reports whether any item of the pasteboard carries type.
static int uc_has_type(NSPasteboard *pb, NSString *type) {
	if ([[pb types] containsObject:type]) {
		return 1;
	}
	for (NSPasteboardItem *item in [pb pasteboardItems]) {
		if ([[item types] containsObject:type]) {
			return 1;
		}
	}
	return 0;
}

// uc_tiff_to_png converts TIFF data to PNG within the image limits. The
// dimensions are checked before the image is decoded, so a small TIFF with
// huge dimensions cannot make the process allocate the bitmap. The result is
// allocated with malloc.
static void *uc_tiff_to_png(NSData *tiff, size_t *len) {
	CGImageSourceRef source = CGImageSourceCreateWithData((__bridge CFDataRef)tiff, NULL);
	if (source == NULL) {
		return NULL;
	}
	CFDictionaryRef properties = CGImageSourceCopyPropertiesAtIndex(source, 0, NULL);
	if (properties == NULL) {
		CFRelease(source);
		return NULL;
	}
	int64_t width = 0;
	int64_t height = 0;
	CFNumberRef width_value = CFDictionaryGetValue(properties, kCGImagePropertyPixelWidth);
	CFNumberRef height_value = CFDictionaryGetValue(properties, kCGImagePropertyPixelHeight);
	BOOL valid = width_value != NULL && height_value != NULL &&
		CFNumberGetValue(width_value, kCFNumberSInt64Type, &width) &&
		CFNumberGetValue(height_value, kCFNumberSInt64Type, &height);
	CFRelease(properties);
	if (!valid || width <= 0 || height <= 0 || width > uc_max_image_side ||
		height > uc_max_image_side || width * height > uc_max_image_pixels) {
		CFRelease(source);
		return NULL;
	}
	CGImageRef image = CGImageSourceCreateImageAtIndex(source, 0, NULL);
	CFRelease(source);
	if (image == NULL) {
		return NULL;
	}
	NSBitmapImageRep *rep = [[NSBitmapImageRep alloc] initWithCGImage:image];
	CGImageRelease(image);
	if (rep == nil) {
		return NULL;
	}
	NSData *png = [rep representationUsingType:NSBitmapImageFileTypePNG properties:@{}];
	[rep release];
	if (png == nil || png.length == 0 || png.length > uc_max_image_bytes) {
		return NULL;
	}
	void *buffer = uc_copy(png.bytes, png.length);
	if (buffer == NULL) {
		return NULL;
	}
	*len = png.length;
	return buffer;
}

// uc_read_files collects the file URLs of every pasteboard item. A directory,
// a missing file and a URL of another scheme are left out.
static void uc_read_files(NSPasteboard *pb, uc_snapshot *out, size_t limit) {
	NSArray *items = [pb pasteboardItems];
	if ([items count] == 0) {
		return;
	}
	NSMutableArray *paths = [NSMutableArray arrayWithCapacity:[items count]];
	NSFileManager *files = [NSFileManager defaultManager];
	for (NSPasteboardItem *item in items) {
		if ([paths count] >= limit) {
			break;
		}
		NSString *value = [item stringForType:@"public.file-url"];
		if (value == nil) {
			continue;
		}
		NSURL *url = [NSURL URLWithString:value];
		if (url == nil || ![url isFileURL]) {
			continue;
		}
		NSString *path = [url path];
		BOOL directory = NO;
		if (path == nil || ![files fileExistsAtPath:path isDirectory:&directory] || directory) {
			continue;
		}
		[paths addObject:path];
	}
	if ([paths count] == 0) {
		return;
	}
	out->paths = calloc([paths count], sizeof(char *));
	if (out->paths == NULL) {
		return;
	}
	for (NSString *path in paths) {
		const char *name = [path fileSystemRepresentation];
		if (name == NULL) {
			continue;
		}
		char *copy = strdup(name);
		if (copy == NULL) {
			continue;
		}
		out->paths[out->files] = copy;
		out->files += 1;
	}
}

static void uc_snapshot_free(uc_snapshot *out) {
	free(out->plain);
	free(out->html);
	free(out->png);
	if (out->paths != NULL) {
		for (size_t i = 0; i < out->files; i++) {
			free(out->paths[i]);
		}
		free(out->paths);
	}
	memset(out, 0, sizeof(*out));
}

// uc_poll returns the current change count. When it differs from previous and
// out is not NULL, out receives the current snapshot with at most max_files
// file paths. Sensitive content is reported without its payload, so its data is
// never read. marker is the type of the origin marker of own writes.
static NSInteger uc_poll(NSInteger previous, uc_snapshot *out, size_t max_files, const char *marker) {
	@autoreleasepool {
		NSPasteboard *pb = [NSPasteboard generalPasteboard];
		NSInteger count = [pb changeCount];
		if (out == NULL || count == previous) {
			return count;
		}
		memset(out, 0, sizeof(*out));
		out->sensitive =
			uc_has_type(pb, @"org.nspasteboard.ConcealedType") ||
			uc_has_type(pb, @"org.nspasteboard.TransientType") ||
			uc_has_type(pb, @"org.nspasteboard.AutoGeneratedType");
		out->owned = uc_has_type(pb, [NSString stringWithUTF8String:marker]);
		out->screenshot =
			uc_has_type(pb, @"public.png") && uc_has_type(pb, @"public.tiff");
		if (out->sensitive) {
			return count;
		}
		// Values above the limit of the pipeline are left out, so one huge
		// pasteboard item cannot fill the memory of the daemon.
		NSData *plain = [pb dataForType:@"public.utf8-plain-text"];
		if (plain != nil && plain.length <= uc_max_value_bytes) {
			out->plain = uc_copy(plain.bytes, plain.length);
			if (out->plain != NULL) {
				out->plain_len = plain.length;
			}
		}
		NSData *html = [pb dataForType:@"public.html"];
		if (html != nil && html.length <= uc_max_value_bytes) {
			out->html = uc_copy(html.bytes, html.length);
			if (out->html != NULL) {
				out->html_len = html.length;
			}
		}
		NSData *png = [pb dataForType:@"public.png"];
		if (png != nil && png.length > 0 && png.length <= uc_max_image_bytes) {
			out->png = uc_copy(png.bytes, png.length);
			if (out->png != NULL) {
				out->png_len = png.length;
			}
		}
		if (out->png == NULL) {
			NSData *tiff = [pb dataForType:@"public.tiff"];
			if (tiff != nil && tiff.length > 0 && tiff.length <= uc_max_image_bytes) {
				out->png = uc_tiff_to_png(tiff, &out->png_len);
			}
		}
		uc_read_files(pb, out, max_files);
		return count;
	}
}

// uc_set_string stores UTF-8 bytes as a string type of item.
static int uc_set_string(NSPasteboardItem *item, const void *bytes, size_t len, NSString *type) {
	NSString *text = [[NSString alloc] initWithBytes:bytes length:len encoding:NSUTF8StringEncoding];
	if (text == nil) {
		return 0;
	}
	[item setString:text forType:type];
	[text release];
	return 1;
}

// uc_write replaces the pasteboard content with the given representations and
// the origin marker inside one change. marker is the type of that marker.
static int uc_write(const void *plain, size_t plain_len, int has_plain,
		const void *html, size_t html_len, int has_html,
		const void *png, size_t png_len, int has_png, const char *marker) {
	@autoreleasepool {
		NSPasteboardItem *item = [[NSPasteboardItem alloc] init];
		if (item == nil) {
			return 1;
		}
		if (has_plain &&
				!uc_set_string(item, plain, plain_len, @"public.utf8-plain-text")) {
			[item release];
			return 1;
		}
		if (has_html) {
			[item setData:[NSData dataWithBytes:html length:html_len] forType:@"public.html"];
		}
		if (has_png) {
			[item setData:[NSData dataWithBytes:png length:png_len] forType:@"public.png"];
		}
		[item setData:[@"unison" dataUsingEncoding:NSUTF8StringEncoding]
			forType:[NSString stringWithUTF8String:marker]];
		NSPasteboard *pb = [NSPasteboard generalPasteboard];
		[pb clearContents];
		BOOL written = [pb writeObjects:@[item]];
		[item release];
		return written ? 0 : 1;
	}
}

// uc_write_files replaces the pasteboard with one file URL item per path and
// the origin marker, which is how Finder and other applications copy files.
static int uc_write_files(const char *const *paths, size_t count, const char *marker) {
	@autoreleasepool {
		NSString *origin = [NSString stringWithUTF8String:marker];
		NSMutableArray *objects = [NSMutableArray arrayWithCapacity:count];
		NSData *value = [@"unison" dataUsingEncoding:NSUTF8StringEncoding];
		for (size_t i = 0; i < count; i++) {
			NSString *path = [NSString stringWithUTF8String:paths[i]];
			if (path == nil) {
				continue;
			}
			NSPasteboardItem *item = [[NSPasteboardItem alloc] init];
			[item setString:[[NSURL fileURLWithPath:path] absoluteString]
				forType:@"public.file-url"];
			[item setData:value forType:origin];
			[objects addObject:item];
			[item release];
		}
		if ([objects count] == 0) {
			return 1;
		}
		NSPasteboard *pb = [NSPasteboard generalPasteboard];
		[pb clearContents];
		if (![pb writeObjects:objects]) {
			return 1;
		}
		// A file URL reaches the pasteboard server lazily. Reading the marker of
		// every item back completes the hand-off, so the content outlives this
		// process.
		for (NSPasteboardItem *written in [pb pasteboardItems]) {
			(void)[written dataForType:origin];
		}
		return 0;
	}
}

static int uc_access_behavior(void) {
	@autoreleasepool {
		NSPasteboard *pb = [NSPasteboard generalPasteboard];
		if (@available(macOS 15.4, *)) {
			return (int)[pb accessBehavior];
		}
		// Older systems have no pasteboard permission model.
		return 2;
	}
}
*/
import "C"

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"
	"unsafe"

	"github.com/lebe-dev/unison/core/ports"
)

// watchBuffer is the number of snapshots buffered before the watcher blocks.
const watchBuffer = 16

// maxFiles bounds the file paths of one pasteboard change.
const maxFiles = 16

// Watch delivers a snapshot for every pasteboard change until ctx is done. The
// current content at the start of watching is not reported.
func (c *Clipboard) Watch(ctx context.Context) (<-chan ports.Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	marker := cMarker()
	baseline := C.uc_poll(0, nil, C.size_t(maxFiles), marker)
	snapshots := make(chan ports.Snapshot, watchBuffer)
	go c.watch(ctx, baseline, marker, snapshots)
	return snapshots, nil
}

// watch polls the change counter and forwards snapshots of every change. It
// owns the origin marker, which it releases when watching stops.
func (c *Clipboard) watch(ctx context.Context, baseline C.NSInteger, marker *C.char, out chan<- ports.Snapshot) {
	defer C.free(unsafe.Pointer(marker))
	defer close(out)
	previous := baseline
	ticker := time.NewTicker(c.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		var raw C.uc_snapshot
		//nolint:gocritic // false positive from the cgo-generated pointer check
		count := C.uc_poll(previous, &raw, C.size_t(maxFiles), marker)
		if count == previous {
			continue
		}
		previous = count
		snapshot, ok := snapshotFrom(&raw)
		if !ok {
			continue
		}
		select {
		case out <- snapshot:
		case <-ctx.Done():
			return
		}
	}
}

// snapshotFrom converts a pasteboard read into a snapshot and releases the C
// buffers. It reports false when the change carries nothing to capture.
func snapshotFrom(raw *C.uc_snapshot) (ports.Snapshot, bool) {
	defer C.uc_snapshot_free(raw)

	owned := raw.owned != 0
	if raw.sensitive != 0 {
		return ports.Snapshot{Sensitive: true, OwnedByUs: owned}, true
	}

	paths := cFilePaths(raw)
	reps := make([]ports.Representation, 0, 3+len(paths))
	if raw.plain != nil {
		reps = append(reps, ports.Representation{
			MIME: MIMETextPlain,
			Data: C.GoBytes(raw.plain, C.int(raw.plain_len)),
		})
	}
	if raw.html != nil {
		reps = append(reps, ports.Representation{
			MIME: MIMETextHTML,
			Data: C.GoBytes(raw.html, C.int(raw.html_len)),
		})
	}
	if raw.png != nil {
		reps = append(reps, ports.Representation{
			MIME: MIMEImagePNG,
			Data: C.GoBytes(raw.png, C.int(raw.png_len)),
		})
	}
	for _, path := range paths {
		reps = append(reps, ports.Representation{MIME: MIMEUnisonFile, FilePath: path})
	}
	if len(reps) == 0 {
		return ports.Snapshot{}, false
	}
	return ports.Snapshot{
		Content: ports.Content{
			Representations: reps,
			Screenshot:      raw.screenshot != 0 && raw.png != nil,
		},
		OwnedByUs: owned,
	}, true
}

// cFilePaths copies the file paths of a pasteboard read into Go strings.
func cFilePaths(raw *C.uc_snapshot) []string {
	if raw.paths == nil || raw.files == 0 {
		return nil
	}
	pointers := unsafe.Slice(raw.paths, int(raw.files))
	paths := make([]string, 0, len(pointers))
	for _, path := range pointers {
		if path != nil {
			paths = append(paths, C.GoString(path))
		}
	}
	return paths
}

// Write replaces the pasteboard content with the given representations and
// marks it as written by this application. Text and a PNG image share one
// pasteboard item, every file becomes an item with a file URL. Files win when
// content carries them together with text or an image.
func (c *Clipboard) Write(ctx context.Context, content ports.Content) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	var (
		plain, html, png          []byte
		hasPlain, hasHTML, hasPNG bool
		files                     []string
	)
	for _, rep := range content.Representations {
		switch {
		case rep.MIME == MIMETextPlain && len(rep.Data) > 0:
			plain, hasPlain = rep.Data, true
		case rep.MIME == MIMETextHTML && len(rep.Data) > 0:
			html, hasHTML = rep.Data, true
		case rep.MIME == MIMEImagePNG && len(rep.Data) > 0:
			png, hasPNG = rep.Data, true
		case rep.FilePath != "":
			files = append(files, rep.FilePath)
		default:
			return fmt.Errorf("%w: mime %q", ErrUnsupportedContent, rep.MIME)
		}
	}

	if len(files) > 0 {
		return writeFiles(files)
	}
	if !hasPlain && !hasHTML && !hasPNG {
		return ErrUnsupportedContent
	}

	plainPtr := cBytes(plain)
	defer C.free(plainPtr)
	htmlPtr := cBytes(html)
	defer C.free(htmlPtr)
	pngPtr := cBytes(png)
	defer C.free(pngPtr)
	marker := cMarker()
	defer C.free(unsafe.Pointer(marker))

	if C.uc_write(plainPtr, C.size_t(len(plain)), cBool(hasPlain),
		htmlPtr, C.size_t(len(html)), cBool(hasHTML),
		pngPtr, C.size_t(len(png)), cBool(hasPNG), marker) != 0 {
		return errors.New("clipboard: write pasteboard failed")
	}
	return nil
}

// writeFiles puts one file URL item per path on the pasteboard.
func writeFiles(files []string) error {
	if len(files) > maxFiles {
		return fmt.Errorf("%w: %d files", ErrUnsupportedContent, len(files))
	}
	paths := make([]*C.char, 0, len(files))
	for _, file := range files {
		if !filepath.IsAbs(file) {
			return fmt.Errorf("%w: path %q is not absolute", ErrUnsupportedContent, file)
		}
		path := C.CString(file)
		defer C.free(unsafe.Pointer(path))
		paths = append(paths, path)
	}
	marker := cMarker()
	defer C.free(unsafe.Pointer(marker))
	if C.uc_write_files(&paths[0], C.size_t(len(paths)), marker) != 0 {
		return errors.New("clipboard: write pasteboard failed")
	}
	return nil
}

// AccessBehavior reports how the system treats programmatic pasteboard reads.
// Systems without the pasteboard permission model report BehaviorAlwaysAllow.
func (c *Clipboard) AccessBehavior(ctx context.Context) (Behavior, error) {
	if err := ctx.Err(); err != nil {
		return BehaviorDefault, err
	}
	return Behavior(C.uc_access_behavior()), nil
}

// cMarker returns the origin marker as a C string, which the caller releases.
func cMarker() *C.char {
	return C.CString(MarkerType)
}

// cBytes copies data into a malloc buffer. An empty payload has no buffer.
func cBytes(data []byte) unsafe.Pointer {
	if len(data) == 0 {
		return nil
	}
	return C.CBytes(data)
}

func cBool(value bool) C.int {
	if value {
		return 1
	}
	return 0
}
