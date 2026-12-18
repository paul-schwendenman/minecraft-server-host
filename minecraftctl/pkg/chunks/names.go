package chunks

// CanonicalDimension maps a dimension name or legacy numeric id ("0", "-1",
// "1") to its name in Dimensions (overworld, nether or end), so callers can
// compare dimensions by name. ok is false for unknown dimensions.
func CanonicalDimension(dimension string) (name string, ok bool) {
	folder, known := dimensionNames[dimension]
	if !known {
		return "", false
	}
	for _, name := range Dimensions {
		if dimensionNames[name] == folder {
			return name, true
		}
	}
	return "", false
}
