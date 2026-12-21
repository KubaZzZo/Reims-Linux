package share

import "encoding/xml"

// SnapshotLimit bounds both Windows GET snapshots and extra verification reads.
const SnapshotLimit = 1 << 20

// DAV properties shared by the server and the standalone guest client.
type multistatus struct {
	XMLName   xml.Name   `xml:"DAV: multistatus"`
	Responses []response `xml:"response"`
}
type response struct {
	Href   string     `xml:"href"`
	Props  properties `xml:"propstat>prop"`
	Status string     `xml:"propstat>status"`
}
type properties struct {
	Collection *struct{} `xml:"resourcetype>collection,omitempty"`
	Size       int64     `xml:"getcontentlength"`
	Modified   string    `xml:"getlastmodified,omitempty"`
	Writable   bool      `xml:"urn:reims writable"`
}
