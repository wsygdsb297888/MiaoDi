// Package qrmini 是 github.com/skip2/go-qrcode 的最小裁剪版：
// 只保留二维码矩阵编码（New → Bitmap），移除了 image / image/color / image/png /
// compress 等全部图像输出代码。
//
// 原项目 Copyright (c) 2014 Tom Harwood，MIT 许可（见同目录 LICENSE）。
// 为什么裁剪：内置完整的 go-qrcode 会让 Go 链接器把 image/png 及其
// compress/flate、compress/zlib 依赖链一起打进 exe（约 150 KB），
// 而本程序只需要二维码的黑白点阵来拼 SVG。
package qrmini

import (
	"errors"
	"log"

	"doumao/internal/qrmini/bitset"
	"doumao/internal/qrmini/reedsolomon"
)

// QRCode 表示一个已编码的二维码（纠错等级常量 Low/Medium/High/Highest 定义在 version.go）。
type QRCode struct {
	Content       string
	Level         RecoveryLevel
	VersionNumber int

	// DisableBorder 关闭二维码四周 4 格静区。
	DisableBorder bool

	encoder *dataEncoder
	version qrCodeVersion

	data   *bitset.Bitset
	symbol *symbol
	mask   int
}

// New 构造二维码。内容过长时返回错误。
func New(content string, level RecoveryLevel) (*QRCode, error) {
	encoders := []dataEncoderType{dataEncoderType1To9, dataEncoderType10To26,
		dataEncoderType27To40}

	var encoder *dataEncoder
	var encoded *bitset.Bitset
	var chosenVersion *qrCodeVersion
	var err error

	for _, t := range encoders {
		encoder = newDataEncoder(t)
		encoded, err = encoder.encode([]byte(content))
		if err != nil {
			continue
		}
		chosenVersion = chooseQRCodeVersion(level, encoder, encoded.Len())
		if chosenVersion != nil {
			break
		}
	}

	if err != nil {
		return nil, err
	} else if chosenVersion == nil {
		return nil, errors.New("content too long to encode")
	}

	return &QRCode{
		Content:       content,
		Level:         level,
		VersionNumber: chosenVersion.version,
		encoder:       encoder,
		data:          encoded,
		version:       *chosenVersion,
	}, nil
}

// Bitmap 返回二维码点阵（bitmap[y][x] 为 true 表示黑块），已包含 4 格静区。
func (q *QRCode) Bitmap() [][]bool {
	q.encode()
	return q.symbol.bitmap()
}

// encode 完成终止符、填充、纠错分块以及最佳掩码选择。
func (q *QRCode) encode() {
	numTerminatorBits := q.version.numTerminatorBitsRequired(q.data.Len())
	q.addTerminatorBits(numTerminatorBits)
	q.addPadding()

	encoded := q.encodeBlocks()

	const numMasks int = 8
	penalty := 0

	for mask := 0; mask < numMasks; mask++ {
		s, err := buildRegularSymbol(q.version, mask, encoded, !q.DisableBorder)
		if err != nil {
			log.Panic(err.Error())
		}

		numEmptyModules := s.numEmptyModules()
		if numEmptyModules != 0 {
			log.Panicf("bug: numEmptyModules is %d (expected 0) (version=%d)",
				numEmptyModules, q.VersionNumber)
		}

		p := s.penaltyScore()
		if q.symbol == nil || p < penalty {
			q.symbol = s
			q.mask = mask
			penalty = p
		}
	}
}

func (q *QRCode) addTerminatorBits(numTerminatorBits int) {
	q.data.AppendNumBools(numTerminatorBits, false)
}

func (q *QRCode) encodeBlocks() *bitset.Bitset {
	type dataBlock struct {
		data          *bitset.Bitset
		ecStartOffset int
	}

	block := make([]dataBlock, q.version.numBlocks())

	start := 0
	end := 0
	blockID := 0

	for _, b := range q.version.block {
		for j := 0; j < b.numBlocks; j++ {
			start = end
			end = start + b.numDataCodewords*8

			numErrorCodewords := b.numCodewords - b.numDataCodewords
			block[blockID].data = reedsolomon.Encode(q.data.Substr(start, end), numErrorCodewords)
			block[blockID].ecStartOffset = end - start

			blockID++
		}
	}

	result := bitset.New()

	working := true
	for i := 0; working; i += 8 {
		working = false
		for j, b := range block {
			if i >= block[j].ecStartOffset {
				continue
			}
			result.Append(b.data.Substr(i, i+8))
			working = true
		}
	}

	working = true
	for i := 0; working; i += 8 {
		working = false
		for j, b := range block {
			offset := i + block[j].ecStartOffset
			if offset >= block[j].data.Len() {
				continue
			}
			result.Append(b.data.Substr(offset, offset+8))
			working = true
		}
	}

	result.AppendNumBools(q.version.numRemainderBits, false)
	return result
}

func (q *QRCode) addPadding() {
	numDataBits := q.version.numDataBits()
	if q.data.Len() == numDataBits {
		return
	}

	q.data.AppendNumBools(q.version.numBitsToPadToCodeword(q.data.Len()), false)

	padding := [2]*bitset.Bitset{
		bitset.New(true, true, true, false, true, true, false, false),
		bitset.New(false, false, false, true, false, false, false, true),
	}

	i := 0
	for numDataBits-q.data.Len() >= 8 {
		q.data.Append(padding[i])
		i = 1 - i
	}

	if q.data.Len() != numDataBits {
		log.Panicf("BUG: got len %d, expected %d", q.data.Len(), numDataBits)
	}
}
