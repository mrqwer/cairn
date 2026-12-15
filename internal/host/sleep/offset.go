package sleep

// OffsetFunc returns the resume_offset of a swap file.
type OffsetFunc func(path string) (uint64, error)
