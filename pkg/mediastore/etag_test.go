package mediastore

import "testing"

func TestMultipartETagMarksWhatCannotBeVerified(t *testing.T) {
	// A single-part ETag is the MD5 of the bytes, so a downloader can check
	// what it got with it.
	if MultipartETag("d41d8cd98f00b204e9800998ecf8427e") {
		t.Fatal("a plain ETag is an MD5 and must stay verifiable")
	}
	// A multipart one is a digest of digests. Treating it as a checksum
	// would have the desktop reject every large video it downloaded
	// correctly, and re-download it for ever.
	if !MultipartETag("3858f62230ac3c915f300c664312c11f-9") {
		t.Fatal("a multipart ETag must not be offered as a checksum")
	}
}
