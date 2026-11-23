# Family Hub · Backend Agent: ticket MVP 1

Nguồn: doc "Family Hub — UAC & ticket MVP 1" (PO). File này tự đủ cho Backend Agent; đừng sửa PRODUCT_BRIEF, mọi đề xuất đổi phạm vi gửi PO kèm "đổi lấy gì".

## 1. Bối cảnh

Family Hub là app iOS riêng cho một gia đình 4 người (Di, vợ, ba, mẹ). MVP 1 chỉ Di dùng thật: ghi chú kiến thức theo chủ đề, flashcard ôn mỗi ngày, lịch sự kiện gia đình, ước mơ chung. Frontend là Flutter (agent khác); bạn làm backend.

Ràng buộc đã chốt (không mở lại nếu Di không yêu cầu):
- Stack: Lambda (Go), DynamoDB, API Gateway, SQS.
- Đăng nhập SĐT + mật khẩu, không OAuth, không đăng ký công khai.
- Mỗi chủ đề = ghi chú + flashcard tạo từ ghi chú; phải có chủ đề trước khi thêm ghi chú/thẻ.
- Flashcard: mặt trước chỉ câu hỏi; mặt sau Làm gì / Từ khóa / Bẫy. Chấm 2 mức: Đã thuộc / Chưa thuộc, có hoàn tác.
- Ước mơ chung: tiến độ là phần trăm và độ nét ảnh, lịch sử góp không ghi tên người góp, không chia theo người.
- Không có màn cài giờ nhắc; app tự push.
- Múi giờ Asia/Ho_Chi_Minh cho mọi mốc ngày.

Cần Di đồng ý (đã nêu cho Di, trong lúc chờ cứ làm tiếp phần không phụ thuộc): hai dịch vụ ngoài danh sách ban đầu là S3 (ảnh ước mơ, ảnh từ vựng; BE-13) và EventBridge Scheduler (push; BE-15). Nếu Di từ chối, báo PO để đổi thiết kế.

## 2. Quy ước

- ID ticket BE-nn; UAC đánh số theo story (AUTH-1.4).
- Size: S = việc nhỏ trong một lần làm; M = một lần làm có test đầy đủ; L = gần một ngày. Lớn hơn L phải tách.
- Contract trước: BE-01 phát hành OpenAPI trước để Frontend làm với dữ liệu giả.
- Mỗi ticket một nhánh, một PR. PR liệt kê UAC đã đạt kèm bằng chứng (test tự động). UAC chưa có bằng chứng coi là chưa đạt.
- Chỉ làm đúng ticket. Phát sinh mới ghi thành ticket đề xuất cho PO.
- Cuối sprint PO ghi "Đã duyệt" hoặc liệt kê chỗ chưa đạt.

Definition of Done cho mọi ticket backend:
- Mỗi UAC có test tự động.
- Mọi API ghi (POST, PUT) nhận header `Idempotency-Key`; gửi lại cùng khóa không tạo bản ghi trùng.
- Mọi mốc ngày dùng múi giờ Asia/Ho_Chi_Minh.
- Không ghi số điện thoại hay mật khẩu vào log.
- Lỗi trả `{code, message}`, `message` là câu tiếng Việt hiển thị được cho người dùng.
- ID tạo mới do client sinh (UUID) để tạo được khi offline; server chấp nhận và kiểm tra trùng.
- Ghi quyết định kỹ thuật (schema DynamoDB, key, GSI) vào BACKEND_BRIEF.

## 3. Quy tắc lịch ôn 2 mức (PO đề xuất, backend dùng cùng quy tắc với Frontend)

Lịch ôn do Frontend tính để ôn offline; backend lưu kết quả, kiểm tra theo cùng quy tắc, và dùng để đếm thẻ đến hạn.

| Tình huống | Kết quả |
| --- | --- |
| Thang khoảng cách | 1, 3, 7, 14, 30, 60, 120 ngày (bậc 1 đến 7) |
| Thẻ mới chấm Đã thuộc | lên bậc 2 (3 ngày) |
| Thẻ mới chấm Chưa thuộc | bậc 1 (1 ngày) và hiện lại ở cuối phiên hôm nay một lần |
| Thẻ cũ chấm Đã thuộc | lên một bậc, tối đa bậc 7 |
| Thẻ cũ chấm Chưa thuộc | về bậc 1 |
| Trạng thái "đã thuộc" | khoảng cách hiện tại ≥ 7 ngày |
| Trạng thái "mới" | chưa từng ôn |
| Trạng thái "đến hạn" | đã ôn ít nhất một lần và ngày ôn kế tiếp là hôm nay hoặc đã qua |
| Thứ tự hàng đợi | quá hạn lâu nhất trước, rồi thẻ mới; tối đa 10 thẻ mới mỗi ngày (cố định, không cho chỉnh) |

## 4. Hợp đồng API tối thiểu

Tiền tố `/v1`. Phát hành đầy đủ bằng OpenAPI ở BE-01 và cập nhật theo từng ticket. Đổi hợp đồng cần Frontend xác nhận trong ticket và PO biết nếu ảnh hưởng UAC.

- `POST /auth/login`, `POST /auth/refresh`, `POST /auth/change-password` (P1)
- `GET /topics`, `POST /topics`
- `GET /topics/{id}/notes`, `POST /topics/{id}/notes`
- `GET /notes/{id}`, `PUT /notes/{id}` (kèm số phiên bản, lệch trả 409), `DELETE /notes/{id}`
- `POST /notes/{id}/cards`, `GET /topics/{id}/cards` (lọc trạng thái, nhóm theo ghi chú, con trỏ phân trang), `PUT /cards/{id}`, `DELETE /cards/{id}`
- `GET /review/queue` (tùy chọn `topicId`), `POST /reviews:batch`, `POST /reviews/{id}:undo`, `GET /review/summary`
- `GET /events` (theo tháng hoặc 30 ngày tới), `POST /events`, `PUT /events/{id}`, `DELETE /events/{id}`, `GET /home/today`, `GET /quotes`
- `GET /goals`, `POST /goals`, `GET /goals/{id}`, `POST /goals/{id}/contributions`, `POST /uploads/presign`
- P1: `POST /devices` (token push), `POST /admin/users`, `POST /admin/users/{id}/reset-password`

## 5. Quyết định PO đã chốt ảnh hưởng backend

- Quên mật khẩu: admin gia đình đặt lại bằng mật khẩu tạm (AUTH-2), không dùng OTP SMS.
- Nhắc sự kiện 08:00: P0 chỉ nhắc trong app; push sự kiện làm sau khi push ôn bài xong (BE-16).
- Sự kiện lặp hằng năm có ngay ở MVP 1; 29/2 hiện vào 28/2 ở năm không nhuận; không có âm lịch; sửa/xoá áp dụng cả chuỗi.
- Trần thẻ mới 10 mỗi ngày, cố định.
- Xoá ghi chú không xoá thẻ; thẻ giữ lại và link ngược báo "Ghi chú nguồn đã bị xoá".
- Ảnh khi tạo ước mơ là bắt buộc.
- Dashboard hiện ước mơ đang chạy có hạn gần nhất; nhiều ước mơ cùng lúc là P2.
- Giờ push ôn bài 07:30 (giờ Việt Nam), cố định.

## 6. Ticket theo sprint

Mỗi ticket liệt kê UAC phải đạt. "Phụ thuộc" là ticket phải xong trước.

### Sprint 1: nền, đăng nhập, chủ đề

#### BE-01 · Hợp đồng OpenAPI sprint 1 và 2 (M)
Phát hành OpenAPI cho các endpoint ở mục 4 thuộc sprint 1 và 2, kèm dữ liệu mẫu để Frontend làm trước. Không phụ thuộc.
UAC liên quan: AUTH-1, KNOW-1, NOTE-1, CARD-1.

#### BE-02 · Nền tảng dev (L)
IaC, bảng DynamoDB một bảng (khóa theo người dùng và theo gia đình), API Gateway có authorizer, khung Lambda Go, CI chạy test.
UAC: đáp ứng Definition of Done.

#### BE-03 · Đăng nhập SĐT + mật khẩu (L) · phụ thuộc BE-02
Đăng nhập, phiên 30 ngày, khóa sau 5 lần sai, lỗi chung một dòng; script tạo tài khoản và gia đình đầu tiên (không có đăng ký công khai).
- AUTH-1.1 Chuẩn hoá "0912345678" hoặc "912345678" thành +84912345678.
- AUTH-1.3 Đúng SĐT và mật khẩu thì vào được; phiên giữ 30 ngày không phải đăng nhập lại.
- AUTH-1.4 Sai thì trả một thông điệp "Số điện thoại hoặc mật khẩu không đúng", không nói cái nào sai.
- AUTH-1.5 Sai 5 lần liên tiếp khóa 15 phút, báo "Thử lại sau 15 phút"; trong 15 phút đúng mật khẩu vẫn bị từ chối; hết 15 phút tự mở.
- AUTH-1.6 Phiên quá 30 ngày thì từ chối và client về màn đăng nhập.
- AUTH-1.7 Không có API đăng ký.
Quyết định Cognito hay tự quản: bạn chọn và ghi vào BACKEND_BRIEF, miễn đạt các UAC trên (khóa đúng 5 lần/15 phút cần kiểm soát được).

#### BE-04 · API chủ đề (M) · phụ thuộc BE-02
Tạo và liệt kê chủ đề kèm số ghi chú và số thẻ; kiểm tra tên trùng.
- KNOW-1.1 Tên không trống, tối đa 40 ký tự, không trùng trong cùng tài khoản.
- KNOW-1.2 Danh sách trả "N ghi chú, M thẻ" đúng với dữ liệu thật.
- KNOW-1.3 Số trên hai tab (ghi chú, thẻ) đúng và cập nhật khi thêm hoặc xoá.
- KNOW-1.5 Không tạo được ghi chú hoặc thẻ ngoài một chủ đề.

### Sprint 2: ghi chú và thẻ

#### BE-05 · API ghi chú (L) · phụ thuộc BE-04
Tạo, sửa, xoá, liệt kê theo chủ đề. Mỗi ghi chú gồm meta (tiêu đề, ngày, số thẻ) và nội dung dạng khối, có số phiên bản; lưu lệch phiên bản trả 409.
- NOTE-1.2 Lưu thành công không mất nội dung; offline thì client lưu local rồi đồng bộ sau (server chấp nhận gửi lại theo khóa idempotency).
- NOTE-1.4 Ghi chú dài đến 200 khối đọc/ghi mượt, không giật (một ghi chú chứa tới 200 khối phải vừa giới hạn item DynamoDB; nếu có nguy cơ vượt thì chia nội dung và ghi quyết định vào BACKEND_BRIEF).
- NOTE-1.5 Hai máy sửa cùng ghi chú: lưu lệch phiên bản trả 409 kèm bản hiện tại, không ghi đè âm thầm.
- KNOW-1.4 Danh sách ghi chú của chủ đề sắp mới nhất trước, mỗi dòng có tiêu đề, hai dòng mô tả, ngày, số thẻ.

#### BE-06 · API thẻ (M) · phụ thuộc BE-05
Tạo, sửa, xoá thẻ gắn ghi chú nguồn (mặt trước, Làm gì, Từ khóa, Bẫy). Chủ đề suy ra từ ghi chú.
- CARD-1.1 Tạo thẻ từ ghi chú; chủ đề lấy theo ghi chú.
- CARD-1.2 Mặt trước và "Làm gì" bắt buộc; Từ khóa và Bẫy tuỳ chọn.
- CARD-1.3 Hỗ trợ tạo liên tiếp nhiều thẻ cùng ghi chú.
- CARD-1.4 Trả kèm tên ghi chú nguồn để hiện "Từ ghi chú: …"; xoá ghi chú không xoá thẻ, thẻ báo "Ghi chú nguồn đã bị xoá".
- CARD-1.5 Thẻ mới ở trạng thái "mới".

### Sprint 3: ôn tập

#### BE-07 · Hàng đợi ôn (L) · phụ thuộc BE-06
Danh sách thẻ phiên ôn hôm nay và số thẻ đến hạn theo chủ đề. Dùng GSI thưa theo ngày ôn để đếm.
- ROOM-1.2 Trả tổng số thẻ cần ôn hôm nay (đến hạn cộng tối đa 10 thẻ mới) bằng đúng số thẻ phiên ôn sẽ đưa ra.
- ROOM-1.3 Trả số thẻ đến hạn riêng từng chủ đề và tổng số thẻ của chủ đề.
- REV-1.5 Thẻ đến hạn trả theo thứ tự quá hạn lâu nhất trước, rồi thẻ mới, tối đa 10 thẻ mới mỗi ngày.

#### BE-08 · Ghi kết quả chấm và hoàn tác (M) · phụ thuộc BE-07
Ghi theo lô (thẻ, kết quả, giờ chấm, khóa idempotency); tính bậc và ngày ôn kế tiếp theo bảng quy tắc; API hoàn tác lần chấm gần nhất.
- REV-1.4 Ngày ôn kế tiếp đúng bảng quy tắc ở mục 3.
- REV-1.6 Gửi lại lô kết quả không ghi trùng (offline rồi đồng bộ).
- REV-2.1 Hoàn tác khôi phục thẻ về trạng thái và lịch ôn trước khi chấm.
- REV-2.2 Hoàn tác được một bước liền sau khi chấm; sau khi đã chấm thẻ kế tiếp thì lần chấm gần nhất vẫn hoàn tác được một bước.
- REV-2.3 Nếu lần chấm đã đồng bộ lên server, hoàn tác cũng đồng bộ và server quay về lịch ôn cũ.

#### BE-09 · Số liệu cuối phiên (S) · phụ thuộc BE-08
Trả số nhớ tốt, số cần ôn lại và chuỗi ngày cơ bản.
- REV-1.7 Màn "Xong hôm nay!" nhận đủ số nhớ tốt, số cần ôn lại, số ngày liền.
- ROOM-1.2 Chuỗi ngày cho đầu màn Phòng riêng.

#### BE-10 · Danh sách thẻ cho lưới (M) · phụ thuộc BE-06
Lọc theo trạng thái (tất cả, đến hạn, mới, đã thuộc), nhóm theo ghi chú nguồn, phân trang bằng con trỏ.
- CARD-2.1 Trả thẻ nhóm theo ghi chú nguồn, mỗi nhóm có tên ghi chú và số thẻ.
- CARD-2.2 Lọc theo trạng thái đúng định nghĩa ở mục 3.
- CARD-2.4 Phân trang đủ để Frontend cuộn 200 thẻ mượt.

### Sprint 4: Dashboard

#### BE-11 · API sự kiện (L) · phụ thuộc BE-03
Tạo, sửa, xoá, truy vấn theo tháng và 30 ngày tới; lặp hằng năm mở rộng ở server; endpoint `/home/today`.
- DASH-3.3 Sự kiện tạo xong xuất hiện ngay; lưu chấp nhận gửi lại không trùng.
- DASH-3.4 Trả sự kiện gần nhất kèm số ngày đếm ngược.
- DASH-3.5 Trả nhóm HÔM NAY và 30 NGÀY TỚI, mỗi sự kiện có tên, giờ, cờ "hằng năm", số ngày còn lại.
- DASH-4.1 `/home/today` trả sự kiện có bật nhắc từ 08:00 giờ Việt Nam của ngày đó cho mọi thành viên gia đình, đến hết ngày.
- DASH-4.2 Sự kiện tắt nhắc không xuất hiện trong nhắc; không phụ thuộc người tạo.
- DASH-5.2 Sự kiện lặp tự xuất hiện mỗi năm cùng ngày tháng; 29/2 hiện vào 28/2 ở năm không nhuận.
- DASH-5.3 Sửa hoặc xoá sự kiện lặp áp dụng cả chuỗi; không có âm lịch ở MVP 1.

#### BE-12 · Bộ câu động lực (S) · phụ thuộc BE-02
Seed ít nhất 30 câu và endpoint trả cả bộ để app lưu offline.
- DASH-1.1 Có đủ bộ câu để không lặp liền kề (việc chọn câu do Frontend làm).
- DASH-1.2 App lưu được bộ câu để hiện cả khi ngoại tuyến.

### Sprint 5: ước mơ chung

#### BE-13 · API ước mơ (L) · phụ thuộc BE-02
Tạo, xem, liệt kê; ảnh tải lên S3 qua presigned URL; trả phần trăm, mốc và gợi ý số tiền mỗi tháng.
- GOAL-1.1 Tạo với tên, số tiền (VND, lớn hơn 0), tháng dự kiến (không sớm hơn tháng hiện tại), ảnh (bắt buộc).
- GOAL-1.2 Ảnh xem trước lúc tạo ở 0%.
- GOAL-1.3 Gợi ý mỗi tháng X = (số tiền − đã góp) / số tháng còn lại; số tháng còn lại = chênh lệch tháng giữa tháng dự kiến và tháng hiện tại. Ví dụ 50.000.000đ, đã góp 18.500.000đ, còn 4 tháng ra 7.875.000đ.
- DASH-2.1 Trả tên, phần trăm và ảnh để Dashboard hiện; Dashboard hiện ước mơ có hạn gần nhất.
- GOAL-2.4 Trả số tháng còn lại; quá hạn thì báo "đã quá hạn".

#### BE-14 · API góp quỹ (M) · phụ thuộc BE-13
Ghi khoản góp (số tiền lớn hơn 0, idempotent), lịch sử không chứa tên người góp, cập nhật tổng và mốc.
- GOAL-2.1 Góp xong tổng tiền và phần trăm cập nhật ngay.
- GOAL-2.2 Mốc 25%, 50%, 75%, 100% chuyển sang đạt khi đạt; phần trăm tối đa 100% dù góp vượt.
- GOAL-2.3 Lịch sử trả ngày và số tiền, mới nhất trước, tuyệt đối không trả tên người góp và không chia theo người.

### Sprint 6: P1

#### BE-15 · Push ôn bài (L) · phụ thuộc BE-07
Đăng ký device token; EventBridge Scheduler đẩy vào SQS lúc 07:30 giờ Việt Nam; worker đếm thẻ đến hạn theo chủ đề rồi gửi qua SNS/APNs; DLQ cho lỗi lặp lại.
- PUSH-1.1 Một push mỗi ngày lúc 07:30, tiêu đề "Đến giờ ôn rồi", nội dung kiểu "Bạn có 5 từ và 60 câu Java cần ôn" (tối đa hai chủ đề lớn nhất, còn lại gộp "và N thẻ khác").
- PUSH-1.2 Không gửi khi không có thẻ đến hạn hoặc khi đã ôn xong hôm nay; không quá một push ôn bài mỗi ngày.

#### BE-16 · Push sự kiện 08:00 (S) · phụ thuộc BE-15, BE-11
- PUSH-2.1 Với sự kiện có bật nhắc, gửi thêm một push lúc 08:00 trong ngày sự kiện cho mọi thành viên có bật thông báo; dùng chung đường push với BE-15.

#### BE-17 · Quản trị tài khoản (M) · phụ thuộc BE-03
- AUTH-2.1 Admin gia đình tạo tài khoản bằng SĐT; hệ thống sinh mật khẩu tạm hiển thị một lần cho admin.
- AUTH-2.2 Đăng nhập lần đầu bằng mật khẩu tạm bắt buộc đổi mật khẩu trước khi vào app.
- AUTH-2.3 Admin đặt lại mật khẩu cho người nhà cũng ra mật khẩu tạm và bắt đổi ở lần đăng nhập kế tiếp (đây là cách giải quyết quên mật khẩu).

#### BE-18 · Thẻ từ vựng (S) · phụ thuộc BE-13, BE-06
- CARD-3.1 Thẻ từ vựng có từ, phiên âm, nghĩa, câu ví dụ, ảnh (tải qua presigned URL, dùng lại S3).
- CARD-3.2 Trả đủ dữ liệu để Frontend tô đậm từ trong câu ví dụ khi ôn.

#### BE-19 · Chuỗi ngày có ngày nghỉ (M) · phụ thuộc BE-09
- STRK-1.1 Ngày được tính vào chuỗi khi ôn ít nhất 5 thẻ.
- STRK-1.2 Bỏ lỡ một ngày thì dùng một ngày nghỉ tự động, chuỗi không mất; mỗi tuần (từ thứ Hai) có 2 ngày nghỉ.
- STRK-1.3 Trả số ngày nghỉ còn lại trong tuần và ngày nghỉ đã dùng (hôm qua) để hiện màn "Quay lại sau ngày bận".
- STRK-1.4 Hết ngày nghỉ mà vẫn bỏ lỡ thì chuỗi về 0.

## 7. Mục tiêu demo (đối chiếu với Frontend)

| Sprint | Demo được |
| --- | --- |
| 1 | Đăng nhập, tạo chủ đề, thấy hai tab Ghi chú và Flashcard với số đếm đúng |
| 2 | Viết ghi chú theo khối, tạo thẻ từ ghi chú, bấm link ngược |
| 3 | Mở Phòng riêng, ôn trong tối đa 2 chạm, vuốt chấm, hoàn tác, xem lưới thẻ |
| 4 | Dashboard có câu động lực, lịch, tạo sự kiện lặp hằng năm, nhắc trong app |
| 5 | Tạo ước mơ, góp quỹ, ảnh nét dần trên Dashboard |
| 6 | Push ôn bài, ngoại tuyến đầy đủ, chuỗi có ngày nghỉ, thẻ từ vựng, admin |
