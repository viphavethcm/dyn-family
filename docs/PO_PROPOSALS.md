# Đề xuất cho PO (phát sinh ngoài ticket, Backend không tự làm)

Mỗi mục ghi rõ "đổi lấy gì". PO duyệt hoặc từ chối; mục nào ảnh hưởng hợp đồng cần Frontend xác nhận.

| ID | Đề xuất | Lý do | Đổi lấy gì | Trạng thái |
| --- | --- | --- | --- | --- |
| P-01 | **BE-00 Bootstrap** (repo, tooling, CI, nền security, tài liệu) | Cần trước BE-01/02 | +1 ticket S ở Sprint 1 | Di đã duyệt chạy |
| P-02 | **4 bảng DynamoDB thay vì 1** (BE-02 ghi "một bảng"): `family-hub-user-<stage>`, `-user-personality-`, `-user-family-`, `-product-config-` | Mỗi Lambda chỉ có quyền trên bảng của mình (S5); dữ liệu tài khoản tách khỏi ghi chú | Mất truy vấn chéo service trong 1 lần gọi (không UAC nào cần). Thêm 3 bảng, chi phí on-demand không đổi | Di đã duyệt, chờ PO ghi nhận |
| P-03 | **`GET /v1/config`** trả các cấu hình không bí mật (`x-proposed: true` trong OpenAPI) | S2; Frontend cần đọc cấu hình mà không hardcode | +1 endpoint nhỏ, nằm trong BE-02 | Chờ PO |
| P-04 | **Đổi `POST /reviews/{id}:undo` thành `POST /reviews/{id}/undo`** | API Gateway HTTP API không hỗ trợ biến đường dẫn dính hậu tố (`{id}:undo`). `POST /reviews:batch` vẫn giữ được | Đổi hợp đồng Sprint 3 trước khi FE làm. Cần FE xác nhận | Chờ PO + FE |
| P-05 | **Access log của API Gateway** | Truy vết sự cố theo request | CloudFormation cần quyền `logs:*Delivery` với Resource `*` (ngoại lệ S5) + ~$0.5/tháng. Hiện chỉ có log của Lambda | Chờ Di |
| P-06 | **CI chạy trên mọi push vào `master`** (không chỉ `release/prod`) | Phát hiện lỗi trước khi phát hành | +1 CodeBuild project + 1 EventBridge rule, ~$0 trong free tier | Chờ Di |
| P-07 | **`family-hub-event-worker` + push** hoãn theo yêu cầu Di; BE-15/BE-16 giữ nguyên khi mở lại | MVP chưa cần thông báo | Sprint 6 lùi; cần duyệt EventBridge Scheduler khi làm | Đã hoãn |
| P-08 | **Endpoint `POST /auth/logout`** (thu hồi refresh token) | Đăng xuất trên máy mất | +1 endpoint nhỏ trong BE-03 | Chờ PO |
