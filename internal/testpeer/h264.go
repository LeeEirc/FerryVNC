package testpeer

import "encoding/hex"

// H264Frames is an Annex B baseline stream generated with libx264, 32x16,
// keyint=60:scenecut=0, zerolatency. An all-red IDR is followed by a P frame
// turning the left half blue and a P frame repeating that picture.
func H264Frames() (red, split, repeat []byte) {
	data, err := hex.DecodeString(
		"000000016742c00ada2ec0440000030004000003000a3c489a800000000168ce" +
			"0fc80000016588843a118a000218f1c00040f63800087949e000000001419a20" +
			"13af0a45000111f8a000223f14000447e2800088fc5000111f8a000223f14000" +
			"447e2800088fc5000111f8a000223f14000447e2800088fc5000111f8a000223" +
			"f14000447e2800088fc700019368e0002ff35000000001419a4014a7")
	if err != nil {
		panic(err)
	}
	return data[:57:57], data[57:147:147], data[147:]
}
