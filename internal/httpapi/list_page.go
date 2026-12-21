package httpapi

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

const listPageMaxLimit = 200

// listPageWindow is the validated offset/limit pair shared by paginated list
// endpoints. Legacy callers that omit limit keep receiving the full array.
type listPageWindow struct {
	Limit  int
	Offset int
}

func parseListWindow(c *gin.Context, defaultLimit int) (listPageWindow, bool) {
	limit, err := parseListInt(c.Query("limit"), defaultLimit)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "limit 必须是整数"})
		return listPageWindow{}, false
	}
	if limit < 1 {
		limit = defaultLimit
	}
	if limit > listPageMaxLimit {
		limit = listPageMaxLimit
	}
	offset := 0
	if raw, exists := c.GetQuery("offset"); exists && strings.TrimSpace(raw) != "" {
		offset, err = parseListInt(raw, 0)
		if err != nil || offset < 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "offset 必须是非负整数"})
			return listPageWindow{}, false
		}
	}
	return listPageWindow{Limit: limit, Offset: offset}, true
}

func parseListInt(raw string, defaultVal int) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultVal, nil
	}
	return strconv.Atoi(raw)
}
