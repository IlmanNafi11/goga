// Package paging holds the one page/page_size validation and offset
// calculation shared by every list endpoint (R12-10). Callers wrap the
// returned error with their own sentinel and message.
package paging

import "fmt"

// Normalize validates page and pageSize: page >= 1, 1 <= pageSize <= max.
// An error is returned when either is out of range; callers map it to
// their own validation error and message.
func Normalize(page, pageSize, max int) (int, int, error) {
	if page < 1 {
		return 0, 0, fmt.Errorf("page must be >= 1")
	}
	if pageSize < 1 || pageSize > max {
		return 0, 0, fmt.Errorf("page_size must be 1-%d", max)
	}
	return page, pageSize, nil
}

// Offset is the SQL OFFSET for a validated page.
func Offset(page, pageSize int) int {
	return (page - 1) * pageSize
}
