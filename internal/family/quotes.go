package family

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// Quote is one motivational sentence (DASH-1.1).
type Quote struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// DefaultQuotes is the seed set (BE-12: at least 30). The first eight come from
// the Dashboard artboard. Di can replace the whole set without a deploy by
// writing product_config "quotes.items" (json array of strings).
var DefaultQuotes = []string{
	"Tiến mỗi ngày một chút. Một năm sau, bạn sẽ không nhận ra mình.",
	"Không cần giỏi mới bắt đầu. Bắt đầu rồi mới giỏi.",
	"Cả nhà cùng hướng về một mục tiêu thì đường dài cũng ngắn lại.",
	"Hôm nay làm xong một việc nhỏ cũng đã hơn hôm qua.",
	"Điều đáng sợ không phải là chậm, mà là dừng lại.",
	"Tiết kiệm hôm nay là tấm vé cho chuyến đi ngày mai.",
	"Ba mươi phút mỗi ngày, bền hơn hứng khởi một tuần.",
	"Chuyện lớn nào cũng bắt đầu từ một bước nhỏ.",
	"Học thêm một điều mới, nhà mình lại thêm một câu chuyện để kể.",
	"Đều đặn quan trọng hơn nhanh.",
	"Một trang ghi chú hôm nay là một lần không phải tra lại ngày mai.",
	"Ôn lại đúng lúc, nhớ được rất lâu.",
	"Ngày bận cũng chỉ cần năm thẻ là giữ được nhịp.",
	"Mỗi đồng góp nhỏ đều đưa cả nhà đến gần ước mơ hơn.",
	"Nghỉ một chút cũng được, miễn là quay lại.",
	"Không ai sinh ra đã biết; chỉ có người chịu học.",
	"Thói quen tốt được xây bằng những ngày bình thường.",
	"Hỏi một câu hôm nay, bớt một lần lúng túng ngày mai.",
	"Chậm mà chắc, cả nhà cùng đi.",
	"Kiến thức là thứ duy nhất càng chia sẻ càng nhiều thêm.",
	"Một bữa cơm đủ mặt cả nhà là một ngày thành công.",
	"Muốn đi xa, hãy chăm từng bước gần.",
	"Đặt mục tiêu rõ ràng, rồi để thời gian làm phần còn lại.",
	"Hôm nay khó hơn hôm qua nghĩa là bạn đang tiến lên.",
	"Ghi lại điều mình học, đó là món quà cho chính mình sau này.",
	"Ước mơ chung làm những việc nhỏ trở nên có ý nghĩa.",
	"Sai một lần là học được một lần.",
	"Kiên nhẫn là sức mạnh lặng lẽ nhất.",
	"Mỗi ngày một thẻ, mỗi tháng một kỹ năng.",
	"Nhà là nơi cả nhà cùng lớn lên.",
	"Bắt đầu từ chỗ bạn đang đứng, với những gì bạn đang có.",
	"Việc hôm nay chớ để ngày mai, nhưng cũng đừng quên nghỉ ngơi.",
}

// KeyQuotes overrides DefaultQuotes from product_config.
const KeyQuotes = "quotes.items"

// QuoteSource reads the optional override.
type QuoteSource interface {
	JSON(ctx context.Context, key string, out any) bool
}

// Quotes returns the current set with stable ids and a version that changes
// whenever the set changes, so the app knows when to download again.
func Quotes(ctx context.Context, src QuoteSource) ([]Quote, string) {
	texts := DefaultQuotes
	var override []string
	if src != nil && src.JSON(ctx, KeyQuotes, &override) && len(override) > 0 {
		texts = override
	}
	out := make([]Quote, 0, len(texts))
	h := sha256.New()
	for i, t := range texts {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		out = append(out, Quote{ID: fmt.Sprintf("q%02d", i+1), Text: t})
		h.Write([]byte(t + "\n"))
	}
	return out, hex.EncodeToString(h.Sum(nil))[:12]
}

func (s *Service) listQuotes(c *gin.Context) {
	items, version := Quotes(c.Request.Context(), s.Config)
	c.JSON(http.StatusOK, gin.H{"items": items, "version": version})
}
