package fastboot

import "encoding/binary"

// Android sparse image format (sparse_format.h).
const (
	sparseMagic      = 0xed26ff3a
	sparseHeaderSize = 28
	chunkHeaderSize  = 12

	chunkTypeRaw      = 0xCAC1
	chunkTypeFill     = 0xCAC2
	chunkTypeDontCare = 0xCAC3
	chunkTypeCRC32    = 0xCAC4
)

// sparseHeader mirrors struct sparse_header (28 bytes, little-endian).
type sparseHeader struct {
	Magic       uint32
	MajorVer    uint16
	MinorVer    uint16
	FileHdrSz   uint16
	ChunkHdrSz  uint16
	BlkSz       uint32
	TotalBlks   uint32
	TotalChunks uint32
	ImageChksum uint32
}

func parseSparseHeader(b []byte) sparseHeader {
	return sparseHeader{
		Magic:       binary.LittleEndian.Uint32(b[0:]),
		MajorVer:    binary.LittleEndian.Uint16(b[4:]),
		MinorVer:    binary.LittleEndian.Uint16(b[6:]),
		FileHdrSz:   binary.LittleEndian.Uint16(b[8:]),
		ChunkHdrSz:  binary.LittleEndian.Uint16(b[10:]),
		BlkSz:       binary.LittleEndian.Uint32(b[12:]),
		TotalBlks:   binary.LittleEndian.Uint32(b[16:]),
		TotalChunks: binary.LittleEndian.Uint32(b[20:]),
		ImageChksum: binary.LittleEndian.Uint32(b[24:]),
	}
}

// chunkHeader mirrors struct chunk_header (12 bytes, little-endian).
type chunkHeader struct {
	ChunkType uint16
	Reserved1 uint16
	ChunkSz   uint32 // in blocks
	TotalSz   uint32 // bytes incl header
}

func parseChunkHeader(b []byte) chunkHeader {
	return chunkHeader{
		ChunkType: binary.LittleEndian.Uint16(b[0:]),
		Reserved1: binary.LittleEndian.Uint16(b[2:]),
		ChunkSz:   binary.LittleEndian.Uint32(b[4:]),
		TotalSz:   binary.LittleEndian.Uint32(b[8:]),
	}
}

// IsSparse reports whether b begins with the sparse magic.
func IsSparse(b []byte) bool {
	return len(b) >= 4 && binary.LittleEndian.Uint32(b[0:]) == sparseMagic
}

// sparseBuilder accumulates a sparse image, the native port of SparseFile.
type sparseBuilder struct {
	data    []byte
	maxSize int
}

func newSparseBuilder() *sparseBuilder { return &sparseBuilder{} }

// initHeader resets the builder with a fresh sparse header and a max size of
// blkSz*blkCount. Mirrors SparseFile::init_header.
func (s *sparseBuilder) initHeader(blkSz uint32, blkCount int) {
	h := make([]byte, sparseHeaderSize)
	binary.LittleEndian.PutUint32(h[0:], sparseMagic)
	binary.LittleEndian.PutUint16(h[4:], 1)                // major_version
	binary.LittleEndian.PutUint16(h[6:], 0)                // minor_version
	binary.LittleEndian.PutUint16(h[8:], sparseHeaderSize) // file_hdr_sz
	binary.LittleEndian.PutUint16(h[10:], chunkHeaderSize) // chunk_hdr_sz
	binary.LittleEndian.PutUint32(h[12:], blkSz)           // blk_sz
	// total_blks(16), total_chunks(20), image_checksum(24) = 0
	s.data = append(s.data[:0], h...)
	if blkCount != 0 {
		s.maxSize = int(blkSz) * blkCount
	}
}

func (s *sparseBuilder) blkSz() uint32       { return binary.LittleEndian.Uint32(s.data[12:]) }
func (s *sparseBuilder) totalBlks() uint32   { return binary.LittleEndian.Uint32(s.data[16:]) }
func (s *sparseBuilder) totalChunks() uint32 { return binary.LittleEndian.Uint32(s.data[20:]) }
func (s *sparseBuilder) addBlks(n uint32) {
	binary.LittleEndian.PutUint32(s.data[16:], s.totalBlks()+n)
}
func (s *sparseBuilder) incChunks() { binary.LittleEndian.PutUint32(s.data[20:], s.totalChunks()+1) }

func (s *sparseBuilder) push(p []byte) { s.data = append(s.data, p...) }

func (s *sparseBuilder) pushChunkHeader(ctype uint16, csz, totalSz uint32) {
	var h [chunkHeaderSize]byte
	binary.LittleEndian.PutUint16(h[0:], ctype)
	binary.LittleEndian.PutUint16(h[2:], 0)
	binary.LittleEndian.PutUint32(h[4:], csz)
	binary.LittleEndian.PutUint32(h[8:], totalSz)
	s.push(h[:])
}

// pushChunk appends a chunk (header + optional data). On overflow it pushes a
// truncated RAW chunk (leaving a 2-block margin) or refuses (returns 0 for
// non-RAW). Returns the number of data bytes pushed. Mirrors push_one_chuck.
func (s *sparseBuilder) pushChunk(ctype uint16, csz, totalSz uint32, data []byte) int {
	blkSz := s.blkSz()
	sz := int(totalSz) - chunkHeaderSize
	if int(totalSz)+len(s.data) > s.maxSize {
		if ctype == chunkTypeRaw {
			blk := (s.maxSize - len(s.data)) / int(blkSz)
			if blk < 2 {
				return 0
			}
			blk -= 2
			csz = uint32(blk)
			sz = blk * int(blkSz)
			totalSz = uint32(chunkHeaderSize + sz)
		} else {
			return 0
		}
	}
	s.pushChunkHeader(ctype, csz, totalSz)
	s.incChunks()
	s.addBlks(csz)
	if data != nil && sz > 0 {
		s.push(data[:sz])
	}
	return sz
}

// pushRawData wraps data as a RAW chunk and pushes it. Mirrors push_raw_data.
func (s *sparseBuilder) pushRawData(data []byte) int {
	blkSz := s.blkSz()
	csz := uint32(len(data)) / blkSz
	totalSz := csz*blkSz + chunkHeaderSize
	return s.pushChunk(chunkTypeRaw, csz, totalSz, data)
}
