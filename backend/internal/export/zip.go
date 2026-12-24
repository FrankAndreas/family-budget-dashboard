package export

import (
	"archive/zip"
	"io"
	"time"
)

// Write writes the files as Python's zipfile does, one row at a time: deflated, dated at, readable by the owner only.
func Write(w io.Writer, files []File, at time.Time) error {
	// MS-DOS date and time, in the server's zone; setting Modified would add a timestamp Python's files don't have
	at = at.Local()
	date := uint16(at.Day() | int(at.Month())<<5 | (at.Year()-1980)<<9)
	clock := uint16(at.Second()/2 | at.Minute()<<5 | at.Hour()<<11)
	archive := zip.NewWriter(w)
	for _, f := range files {
		header := &zip.FileHeader{
			Name: f.Name, Method: zip.Deflate, ModifiedDate: date, ModifiedTime: clock,
			// Made on Unix, mode 0600
			CreatorVersion: 3 << 8, ExternalAttrs: 0o600 << 16,
		}
		entry, err := archive.CreateHeader(header)
		if err != nil {
			return err
		}
		if f.Header == nil {
			_, err = io.WriteString(entry, f.Text)
		} else {
			err = writeCSV(entry, f.Header, f.Rows)
		}
		if err != nil {
			return err
		}
	}
	return archive.Close()
}
