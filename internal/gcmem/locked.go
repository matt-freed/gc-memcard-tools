package gcmem

import "hash/crc32"

// A few games store the serial number of the card inside a save and refuse
// the save on any other card. The offsets and checksums follow Dolphin.

// serials returns the two values that games derive from the card's header.
func (c *Card) serials() (s1, s2 uint32) {
	for i := 0; i < 32; i += 8 {
		s1 ^= be32(c.Data, i)
		s2 ^= be32(c.Data, i+4)
	}
	return s1, s2
}

// resign patches the data of a save that is locked to a card so that this
// card's games accept it. It reports whether it was such a save.
func (c *Card) resign(e *Entry, data []byte) bool {
	s1, s2 := c.serials()
	switch name := string(e.rawFilename()); {
	case name == "f_zero.dat" && len(data) == 4*BlockSize:
		put16(data, 0x2066, int(s1>>16))
		put16(data, 0x2060, int(s1&0xFFFF))
		put16(data, 0x7580, int(s2>>16))
		put16(data, 0x2200, int(s2&0xFFFF))
		put16(data, 0, int(crc16(data[2:0x8000])))
		return true
	case (name == "PSO_SYSTEM" || name == "PSO3_SYSTEM") && len(data) >= 2*BlockSize:
		end := 0x2164
		if name == "PSO3_SYSTEM" {
			end = 0x2174
		}
		put32(data, 0x2158, s1)
		put32(data, 0x215C, s2)
		put32(data, 0x2048, psoCRC(data[0x204C:end]))
		return true
	}
	return false
}

// crc16 is CRC-16/X-25.
func crc16(b []byte) uint16 {
	crc := uint16(0xFFFF)
	for _, x := range b {
		crc ^= uint16(x)
		for range 8 {
			if crc&1 != 0 {
				crc = crc>>1 ^ 0x8408
			} else {
				crc >>= 1
			}
		}
	}
	return ^crc
}

// psoCRC is CRC-32 with an initial register of 0xDEBB20E3. crc32.Update
// inverts the register on the way in and out.
func psoCRC(b []byte) uint32 {
	return crc32.Update(^uint32(0xDEBB20E3), crc32.IEEETable, b)
}
