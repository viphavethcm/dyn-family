// Package apierr defines the only error shape the API returns: {code, message},
// where message is a Vietnamese sentence safe to show to the user (DoD, S8).
// Internal details (stack traces, AWS errors) never leave the service.
package apierr

import (
	"errors"
	"net/http"
)

// Error is an error that maps to an HTTP response.
type Error struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
	// Extra is merged into the body, e.g. {"current": <note>} on a version conflict.
	Extra map[string]any `json:"-"`
	// RetryAfterSeconds sets the Retry-After header when > 0.
	RetryAfterSeconds int `json:"-"`
}

func (e *Error) Error() string { return e.Code }

// With returns a copy carrying extra body fields.
func (e *Error) With(key string, value any) *Error {
	c := *e
	c.Extra = map[string]any{}
	for k, v := range e.Extra {
		c.Extra[k] = v
	}
	c.Extra[key] = value
	return &c
}

// Body returns the JSON body for the response.
func (e *Error) Body() map[string]any {
	body := map[string]any{"code": e.Code, "message": e.Message}
	for k, v := range e.Extra {
		if k != "code" && k != "message" {
			body[k] = v
		}
	}
	return body
}

func newErr(status int, code, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

// Catalog. Codes are stable (Frontend switches on them); messages may be reworded.
var (
	ValidationFailed       = newErr(http.StatusBadRequest, "VALIDATION_FAILED", "Dữ liệu gửi lên chưa hợp lệ. Vui lòng kiểm tra lại.")
	InvalidCursor          = newErr(http.StatusBadRequest, "INVALID_CURSOR", "Không tải được trang tiếp theo. Vui lòng tải lại danh sách.")
	IdempotencyKeyRequired = newErr(http.StatusBadRequest, "IDEMPOTENCY_KEY_REQUIRED", "Thiếu mã chống gửi trùng. Vui lòng cập nhật ứng dụng.")
	Unauthorized           = newErr(http.StatusUnauthorized, "UNAUTHORIZED", "Phiên đăng nhập đã hết hạn. Vui lòng đăng nhập lại.")
	SessionExpired         = newErr(http.StatusUnauthorized, "SESSION_EXPIRED", "Phiên đăng nhập đã hết hạn. Vui lòng đăng nhập lại.")
	InvalidCredentials     = newErr(http.StatusUnauthorized, "AUTH_INVALID_CREDENTIALS", "Số điện thoại hoặc mật khẩu không đúng")
	Forbidden              = newErr(http.StatusForbidden, "FORBIDDEN", "Bạn không có quyền thực hiện thao tác này.")
	NotFound               = newErr(http.StatusNotFound, "NOT_FOUND", "Không tìm thấy dữ liệu.")
	TopicNotFound          = newErr(http.StatusNotFound, "TOPIC_NOT_FOUND", "Chủ đề không còn tồn tại. Vui lòng chọn chủ đề khác.")
	RouteNotFound          = newErr(http.StatusNotFound, "ROUTE_NOT_FOUND", "Không tìm thấy chức năng này.")
	IDConflict             = newErr(http.StatusConflict, "ID_CONFLICT", "Dữ liệu với mã này đã tồn tại.")
	TopicNameTaken         = newErr(http.StatusConflict, "TOPIC_NAME_TAKEN", "Bạn đã có chủ đề với tên này.")
	PhoneTaken             = newErr(http.StatusConflict, "PHONE_TAKEN", "Số điện thoại này đã có tài khoản.")
	WrongPassword          = newErr(http.StatusBadRequest, "WRONG_PASSWORD", "Mật khẩu hiện tại không đúng.")
	ReviewNotLatest        = newErr(http.StatusConflict, "REVIEW_NOT_LATEST", "Chỉ hoàn tác được lần chấm gần nhất của thẻ.")
	VersionConflict        = newErr(http.StatusConflict, "VERSION_CONFLICT", "Nội dung đã được sửa trên thiết bị khác. Vui lòng xem bản mới nhất.")
	IdempotencyInProgress  = &Error{Status: http.StatusConflict, Code: "IDEMPOTENCY_IN_PROGRESS", Message: "Yêu cầu trước đó đang được xử lý. Vui lòng thử lại sau giây lát.", RetryAfterSeconds: 1}
	PayloadTooLarge        = newErr(http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "Nội dung quá lớn. Vui lòng chia nhỏ rồi thử lại.")
	IdempotencyKeyReused   = newErr(http.StatusUnprocessableEntity, "IDEMPOTENCY_KEY_REUSED", "Mã chống gửi trùng đã được dùng cho một yêu cầu khác.")
	AuthLocked             = &Error{Status: http.StatusTooManyRequests, Code: "AUTH_LOCKED", Message: "Thử lại sau 15 phút", RetryAfterSeconds: 900}
	TooManyRequests        = &Error{Status: http.StatusTooManyRequests, Code: "TOO_MANY_REQUESTS", Message: "Bạn thao tác hơi nhanh. Vui lòng thử lại sau giây lát.", RetryAfterSeconds: 2}
	Internal               = newErr(http.StatusInternalServerError, "INTERNAL_ERROR", "Đã có lỗi xảy ra. Vui lòng thử lại sau.")
	NotImplemented         = newErr(http.StatusNotImplemented, "NOT_IMPLEMENTED", "Tính năng này đang được phát triển.")
	ServiceUnavailable     = &Error{Status: http.StatusServiceUnavailable, Code: "SERVICE_UNAVAILABLE", Message: "Hệ thống đang bận. Vui lòng thử lại sau giây lát.", RetryAfterSeconds: 2}
)

// Catalog lists every error, so tests can compare it with api/openapi.yaml.
var Catalog = []*Error{
	ValidationFailed, InvalidCursor, IdempotencyKeyRequired, Unauthorized, SessionExpired,
	InvalidCredentials, Forbidden, NotFound, TopicNotFound, RouteNotFound, IDConflict,
	TopicNameTaken, ReviewNotLatest, PhoneTaken, WrongPassword, VersionConflict, IdempotencyInProgress, PayloadTooLarge, IdempotencyKeyReused,
	AuthLocked, TooManyRequests, Internal, NotImplemented, ServiceUnavailable,
}

// Validation returns VALIDATION_FAILED with a specific Vietnamese message.
func Validation(message string) *Error {
	e := *ValidationFailed
	e.Message = message
	return &e
}

// From converts any error into an API error. Unknown errors become INTERNAL_ERROR
// so their text is never exposed.
func From(err error) *Error {
	var apiErr *Error
	if errors.As(err, &apiErr) {
		return apiErr
	}
	return Internal
}
