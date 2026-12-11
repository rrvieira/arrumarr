package library

import "slices"

// Disk is a disk that holds the library, or part of it, as Radarr and Sonarr
// see it.
type Disk struct {
	Free  int64
	Total int64
	// Movies and TV tell what it holds: root folders of Radarr, of Sonarr.
	Movies bool
	TV     bool
}

// Name names what the disk holds, for when there are several: "Movies",
// "TV", or "Movies and TV".
func (d Disk) Name() string {
	switch {
	case d.Movies && d.TV:
		return "Movies and TV"
	case d.Movies:
		return "Movies"
	}
	return "TV"
}

// Low tells whether its free space is below threshold. Nothing is low when
// threshold is 0.
func (d Disk) Low(threshold int64) bool {
	return threshold > 0 && d.Free < threshold
}

// MergeDisks returns ds, in order, with those that are the same disk as one.
func MergeDisks(ds []Disk) []Disk {
	merged := []Disk{}
	for _, d := range ds {
		i := slices.IndexFunc(merged, func(m Disk) bool { return sameDisk(m, d) })
		if i < 0 {
			merged = append(merged, d)
			continue
		}
		merged[i].Movies = merged[i].Movies || d.Movies
		merged[i].TV = merged[i].TV || d.TV
	}
	return merged
}

// sameDisk tells whether a and b are one disk. Radarr and Sonarr see their
// own mounts, whose paths tell nothing of the other's, so the disk is told
// by its size, and its free space, which downloads may change a little
// between the two readings.
func sameDisk(a, b Disk) bool {
	return a.Total == b.Total && abs(a.Free-b.Free) <= a.Total/100
}

func abs(n int64) int64 {
	if n < 0 {
		return -n
	}
	return n
}
