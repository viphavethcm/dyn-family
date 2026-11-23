# Trả lời `docs/api-assumptions.md` của Frontend (FE-01)

Nguồn sự thật: [api/openapi.yaml](../api/openapi.yaml). Di chuyển file này cho Frontend.
Dòng có **[Đổi]** là chỗ hợp đồng khác giả định của FE, cần FE xác nhận.

| ID | Giả định FE | Trả lời Backend |
| --- | --- | --- |
| A-1 | `POST /v1/auth/login` `{phone, password}` → `{token, expiresAt?}` | **[Đổi]** Trả `Session`: `accessToken`, `accessTokenExpiresAt`, `refreshToken`, `sessionExpiresAt`, `user{id, familyId, displayName, role, mustChangePassword}`. Access token hạn ngắn (đề xuất 1 giờ); app dùng `POST /v1/auth/refresh` để lấy token mới tới hết `sessionExpiresAt` = 30 ngày từ lúc đăng nhập (không gia hạn). Lý do: token 30 ngày không thu hồi được nếu lộ. App lưu cả hai token trong Keychain. SĐT gửi nguyên dạng người dùng gõ, server chuẩn hoá. Khoá 5 lần/15 phút do **server** thực thi: `429 AUTH_LOCKED` + `Retry-After`; sai thông tin: `401 AUTH_INVALID_CREDENTIALS`. |
| A-2 | `GET /v1/config` | Đề xuất (`x-proposed`), **cần đăng nhập**. Trả `{values: {khoá: giá trị có kiểu}, version}`; chỉ dòng `public`, không bao giờ có secret. Đổi `version` thì tải lại. |
| A-3 | Ghi có `Idempotency-Key` | Đúng. Bắt buộc với POST/PUT, tuỳ chọn (nên gửi) với DELETE, không dùng cho `/auth/*`. Server giữ khoá **7 ngày**. Cùng khoá + body khác → `422 IDEMPOTENCY_KEY_REUSED`. Lần đầu đang chạy → `409 IDEMPOTENCY_IN_PROGRESS` + `Retry-After: 1`. Gửi lại thành công trả đúng phản hồi lần đầu + header `Idempotent-Replayed: true`. Khoá dạng `[A-Za-z0-9_-]{8,128}` (UUID v4 hợp lệ). |
| A-4 | `Authorization: Bearer`, 401 khi sai/hết hạn | **[Đổi một phần]** Bearer đúng. Nhưng lỗi xác thực do API Gateway trả, không theo `{code, message}`: thiếu header → `401 {"message":"Unauthorized"}`; token sai/hết hạn → **`403`** `{"message":"Forbidden"}`. App coi cả hai là hết phiên: refresh một lần, thất bại thì xoá Keychain và về màn đăng nhập. |
| A-5 | `409` lệch phiên bản | Body `{code: "VERSION_CONFLICT", message, current: <Note>}` (thẻ: `current: <Card>`). |
| A-6 | Thử lại `429/502/503/504` | Đồng ý. `429` và `503` có `Retry-After` (giây); `502/504` từ gateway không có. Không thử lại `4xx` khác. |
| A-7 | ID do client sinh | `POST` kèm `id` (UUID v4) trong body. ID đã tồn tại → `409 ID_CONFLICT` (trừ khi gửi lại cùng `Idempotency-Key`, khi đó nhận lại phản hồi cũ). |

Thêm cho FE:
- Mock server: `npx @stoplight/prism-cli mock api/openapi.yaml` dùng các ví dụ trong file.
- Mã lỗi ổn định liệt kê ở `components.schemas.Error.code`.
- **Đề xuất P-04**: Sprint 3 đổi `POST /reviews/{id}:undo` thành `POST /reviews/{id}/undo` (API Gateway HTTP API
  không nhận biến dính hậu tố). Chưa nằm trong file vì thuộc BE-08.
- Khối ghi chú: `type ∈ {paragraph, heading, bullet, numbered, quote, code, todo}`, `text` ≤ 1000 ký tự,
  tối đa 200 khối; `level` 1–3 cho heading, `checked` cho todo. FE muốn thêm loại khối thì báo trước BE-05.
