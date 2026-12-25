package websocket

// pageBounds returns the slice bounds for a 1-based page.
// A page or size large enough to overflow int is treated as past the end,
// so the caller gets an empty page instead of a negative slice bound.
func pageBounds(page, size, total int) (int, int) {
	if page < 1 {
		page = 1
	}
	if size < 1 {
		return total, total
	}
	if page > 1 && page-1 > total/size {
		return total, total
	}
	start := (page - 1) * size
	if start >= total {
		return total, total
	}
	end := total
	if size < total-start {
		end = start + size
	}
	return start, end
}
