# Family Hub — Backend: ticket đợt Revamp MVP 1 (R1)

Dành cho Backend Agent. File này là **phần bổ sung** cho `BACKEND_TICKETS.md` (BE-01 đến BE-19, đã release). Đọc file cũ để nắm quy ước, bảng quy tắc lịch ôn và hợp đồng API; chỉ làm những gì ghi dưới đây. Mọi quy ước (Idempotency-Key, offline-first, múi giờ Asia/Ho_Chi_Minh, DoD) giữ nguyên.

Thiết kế nguồn: "Family Hub — UI/UX MVP 1 revamp" (đã duyệt tạm). Yêu cầu gốc của Di xem ở mục 1.

## 1. Bối cảnh: Di đã dùng MVP 1 và yêu cầu

1. Ghi chú + Kiến thức gom vào **Phòng riêng** (chỉ phần của Di, người khác không có). App chỉ còn 2 tab: Phòng khách, Phòng riêng.
2. Tạo ghi chú **không bắt buộc** tạo flashcard. Ghi chú là sổ kiến thức đầy đủ; flashcard chỉ để ôn.
3. Đổi nhãn "Bẫy" thành "**Note**".
4. Màn flashcard của một chủ đề: chỉ hiện flashcard, có bộ lọc **Đến hạn** và **Đã thuộc**; không chọn gì = tất cả; bỏ chú thích chấm màu.
5. Màn ôn chia rõ theo chủ đề, mỗi chủ đề có số flashcard cần ôn.

## 2. Ticket thay thế hoặc sửa ticket cũ

| Ticket cũ | Thay đổi |
| --- | --- |
| BE-04 API chủ đề | thêm màu, biểu tượng (BE-20) |
| BE-06 API thẻ | thẻ không còn bắt buộc gắn ghi chú (BE-22) |
| BE-07 Hàng đợi ôn (ROOM-1.3) | thêm số cần ôn theo chủ đề cho Phòng riêng (BE-21) |
| BE-10 Danh sách thẻ cho lưới | bỏ nhóm theo ghi chú, lọc nhiều lựa chọn (BE-23) |
| BE-05 API ghi chú | thêm "yêu thích" (BE-24) |

## 3. Quyết định PO cho đợt này (nếu Di đổi, PO báo lại)

- **Con số "cần ôn" của một chủ đề** = số thẻ mà phiên ôn chủ đề đó sẽ đưa ra: thẻ đến hạn + thẻ mới còn trong trần hôm nay. Trần thẻ mới vẫn là **10 mỗi ngày cho cả tài khoản**, tính theo ngày Asia/Ho_Chi_Minh, trừ dần khi thẻ mới được chấm lần đầu. Tổng đầu màn = số thẻ của "Ôn tất cả". Tổng các badge chủ đề có thể lớn hơn tổng đầu màn (vì thẻ mới dùng chung một trần); điều này chấp nhận được.
- Thẻ **có thể không gắn ghi chú** (thiết kế: "Gắn với ghi chú, không bắt buộc"). Thẻ luôn thuộc đúng một chủ đề.
- Nhãn "Bẫy" chỉ đổi ở màn hình. **Giữ nguyên tên trường dữ liệu** (`trap`, loại khối `trap`) để không phải migrate. Ghi vào OpenAPI: "hiển thị là Note".
- "Yêu thích ghi chú" xuất hiện trong thiết kế dù Di chưa yêu cầu. PO đề nghị giữ vì rẻ (một cờ boolean); Di có thể gạt đi, khi đó bỏ BE-24 và FE-27 phần ngôi sao.
- Chủ đề cũ chưa có màu và biểu tượng: gán mặc định khi đọc (màu theo thứ tự tạo trong 8 màu, biểu tượng `book`), không cần job migrate.

## 4. Ticket

Thứ tự đề xuất: BE-20 và BE-22 trước (Frontend cần để làm màn), rồi BE-21, BE-23, BE-24. Cập nhật OpenAPI trước khi code, Frontend làm theo dữ liệu giả.

### BE-20 · Chủ đề có màu và biểu tượng (S) · sửa BE-04
Chủ đề lưu thêm `color` và `icon`; danh sách chủ đề trả kèm số liệu cho Phòng riêng.
- R1-20.1 `color` thuộc 8 giá trị: `xoai`, `dao`, `la`, `bachha`, `troi`, `oaihuong`, `hong`, `cat`. `icon` thuộc 9 giá trị: `coffee`, `chat`, `db`, `nodes`, `globe`, `rocket`, `book`, `code`, `leaf`. Giá trị lạ trả 400.
- R1-20.2 Tạo chủ đề không gửi màu hoặc biểu tượng thì dùng mặc định (màu lần lượt theo số chủ đề đã có, biểu tượng `book`).
- R1-20.3 `GET /topics` trả cho mỗi chủ đề: `noteCount`, `cardCount`, `color`, `icon`, `reviewCount` (xem BE-21). Các số đúng với dữ liệu thật và đổi ngay khi thêm hoặc xoá ghi chú hoặc thẻ.
- R1-20.4 Chủ đề tạo từ MVP 1 (không có màu, biểu tượng) vẫn đọc được và nhận mặc định ở R1-20.2, không lỗi.
- R1-20.5 Tên chủ đề vẫn: không trống, tối đa 40 ký tự, không trùng (KNOW-1.1).

### BE-21 · Số thẻ cần ôn theo chủ đề và tổng cho Phòng riêng (M) · sửa BE-07
Một lần gọi cho đầu màn Phòng riêng, tính trên chỉ mục thưa theo ngày ôn đã có.
- R1-21.1 `GET /review/overview` trả `{ totalToReview, streak, topics: [{ topicId, reviewCount }] }`.
- R1-21.2 `reviewCount` của chủ đề = thẻ đến hạn của chủ đề + thẻ mới của chủ đề còn nằm trong trần mới hôm nay (mục 3). Chủ đề không còn gì cần ôn trả 0.
- R1-21.3 `totalToReview` luôn **bằng đúng** số thẻ trong `GET /review/queue` (không lọc chủ đề) tại cùng thời điểm; kiểm thử tự động so hai số này.
- R1-21.4 `GET /review/queue?topicId=…` chỉ trả thẻ của chủ đề đó, theo đúng thứ tự (quá hạn lâu nhất trước, rồi thẻ mới) và đúng trần mới còn lại; số thẻ trả về bằng `reviewCount` của chủ đề đó.
- R1-21.5 Qua nửa đêm giờ Việt Nam, trần thẻ mới đặt lại về 10.
- R1-21.6 Số đếm không quét toàn bộ thẻ: đọc từ chỉ mục thưa; 500 thẻ đến hạn vẫn trả dưới 300 ms (đo bằng test tải nhỏ, ghi kết quả vào BACKEND_BRIEF).

### BE-22 · Ghi chú độc lập với thẻ, thẻ gắn ghi chú tuỳ chọn (M) · sửa BE-05, BE-06
- R1-22.1 Tạo và lưu ghi chú chỉ cần chủ đề; không có bước hay trường nào bắt buộc thẻ. Ghi chú 0 thẻ trả `cardCount: 0`.
- R1-22.2 Thêm `POST /topics/{id}/cards` (thẻ không bắt buộc ghi chú). `POST /notes/{id}/cards` vẫn dùng được, chủ đề lấy theo ghi chú.
- R1-22.3 Thẻ có `noteId` rỗng hợp lệ. Mặt trước và "Làm gì" vẫn bắt buộc; Từ khóa và "Note" (trường `trap`) tuỳ chọn.
- R1-22.4 Thẻ gắn ghi chú phải cùng chủ đề với ghi chú; khác chủ đề trả 400.
- R1-22.5 Sửa thẻ được phép đổi hoặc gỡ ghi chú gắn (`noteId` về rỗng).
- R1-22.6 Thẻ phân biệt được hai trường hợp: chưa từng gắn ghi chú (`noteId` rỗng) và ghi chú nguồn đã bị xoá (`noteDeleted: true`, giữ nguyên quyết định cũ: xoá ghi chú không xoá thẻ).
- R1-22.7 Dữ liệu từ MVP 1 (mọi thẻ đều có ghi chú) đọc ghi bình thường, không migrate.
- R1-22.8 OpenAPI mô tả trường `trap` và loại khối `trap` là "hiển thị Note"; không đổi tên trường.

### BE-23 · Danh sách thẻ của chủ đề: phẳng, lọc nhiều lựa chọn (S) · sửa BE-10
- R1-23.1 `GET /topics/{id}/cards?status=due,done` nhận danh sách trạng thái (`due`, `new`, `done`). **Không có `status` thì trả tất cả.** Nhiều trạng thái là hợp (OR): `due,done` trả thẻ đến hạn cộng thẻ đã thuộc, mỗi thẻ một lần.
- R1-23.2 Trạng thái tính đúng mục 3 của BACKEND_TICKETS.md (mới, đến hạn, đã thuộc ≥ 7 ngày).
- R1-23.3 Danh sách phẳng, không còn nhóm theo ghi chú (bỏ `group` khỏi phản hồi; ai đã dùng thì cập nhật OpenAPI). Mỗi thẻ có `noteId`, `noteTitle` (rỗng nếu không có), `noteDeleted`, `status`, số thứ tự ổn định theo ngày tạo.
- R1-23.4 Phản hồi có `totalCount` (tất cả thẻ của chủ đề, không phụ thuộc bộ lọc) và `shownCount` (số thẻ khớp bộ lọc), để màn hình hiện "Đang hiện N thẻ" và phân biệt "chưa có thẻ nào" với "bộ lọc không có thẻ".
- R1-23.5 Vẫn phân trang bằng con trỏ; 200 thẻ cuộn mượt (CARD-2.4).

### BE-24 · Yêu thích ghi chú (S) · sửa BE-05 · chờ Di xác nhận giữ
- R1-24.1 Ghi chú có cờ `favorite`. `PUT /notes/{id}/favorite` bật hoặc tắt, gọi lặp lại không đổi kết quả (idempotent).
- R1-24.2 Đổi `favorite` **không tăng số phiên bản nội dung** và không gây 409 cho người đang sửa nội dung.
- R1-24.3 Danh sách ghi chú trả `favorite`; thứ tự mặc định vẫn mới nhất trước (KNOW-1.4); bản thiết kế chưa có sắp xếp theo yêu thích nên không làm.
- R1-24.4 Hoạt động được khi offline qua hàng đợi đồng bộ (Idempotency-Key).

## 5. Không làm trong đợt này

Widget màn hình chính, tiện ích Chia sẻ từ Safari và bản chữ lớn Phòng riêng của ba mẹ (đều có trong canvas) vẫn là P2 theo quyết định cũ. Phòng khách, Sự kiện, Ước mơ, Đăng nhập không đổi.

## 6. Mục tiêu demo (đối chiếu với Frontend)

- Mở Phòng riêng: thấy từng chủ đề với màu, biểu tượng, số ghi chú, số thẻ, số cần ôn đúng (BE-20, BE-21).
- Tạo ghi chú không thẻ, sau đó thêm thẻ không gắn ghi chú, lọc thẻ Đến hạn và Đã thuộc (BE-22, BE-23).
- Đánh dấu yêu thích một ghi chú đang mở ở máy khác mà không bị xung đột (BE-24).

## 7. Câu hỏi còn mở cho PO

- Số "cần ôn" của chủ đề (mục 3) đang theo đề xuất của PO; chưa có xác nhận của Di.
- Giữ hay bỏ yêu thích ghi chú.
