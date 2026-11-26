# BACKEND_BRIEF: quyết định kỹ thuật

Cập nhật theo từng ticket (DoD). Mỗi quyết định ghi: chọn gì, vì sao, đổi lấy gì.

## 1. Kiến trúc (Di duyệt 2026-11-23)

| Thành phần | Tên AWS | Ghi chú |
| --- | --- | --- |
| API Gateway HTTP API | `family-hub-ingress-apigw`, stage `prod` | Rẻ hơn REST API ~70%. Throttle 20 req/s, burst 50. Không có WAF (đề xuất khi public) |
| Lambda authorizer | `family-hub-user-authorizer` | Payload 2.0, simple response, cache 300 s theo header Authorization. Chỉ xác minh token, không có quyền DB |
| Lambda | `family-hub-user` | Tài khoản, đăng nhập (BE-03), `GET /v1/config`. Function duy nhất sẽ được đọc khoá ký token |
| Lambda | `family-hub-user-personality` | Chủ đề, ghi chú, thẻ, ôn tập: dữ liệu riêng từng người |
| Lambda | `family-hub-user-family` | Sự kiện, lịch, ước mơ, câu động lực, Dashboard: dữ liệu chung gia đình |
| Lambda | `family-hub-event-worker` | **Hoãn** (thông báo chưa làm ở MVP) |

- Tách theo domain, không gộp một Lambda và không mỗi endpoint một Lambda. Lý do: mỗi Lambda chỉ có quyền
  trên dữ liệu của nó (S5); chi phí Lambda không phụ thuộc số function.
- Go 1.26, `provided.al2023`, arm64, 256 MB, timeout 10 s. Một Go module, mỗi function một `cmd/<tên>`,
  dùng chung `internal/platform`.
- HTTP framework: **Gin** (Di chốt), chạy trên Lambda qua `aws-lambda-go-api-proxy` (adapter HTTP API v2).
  `internal/platform/web` dựng engine dùng chung: recover panic, log request không header/body, header bảo mật,
  giới hạn body 1 MB, 404 dạng `{code, message}`, tắt redirect dấu `/` cuối.
- HTTP API đặt tên stage vào đầu đường dẫn (`/prod/v1/...`); adapter không tự bỏ nên `web.Lambda` gọi
  `StripBasePath("/" + STAGE)`. Test `TestRoutesThroughLambdaAdapterWithStagePrefix` chạy qua adapter với event thật.
- Route khai báo ở hai nơi: Gin (`:id`) và `template.yaml` (`{id}`). Test `TestRoutesMatchCodeTemplateAndOpenAPI`
  bắt buộc code, gateway và OpenAPI có cùng danh sách route.
- Region `ap-southeast-1` (Di xác nhận), truyền lúc deploy, không có trong template.
- **stg và prod dùng chung tài khoản 864589134711** (Di chốt 2026-11-23). **Một pipeline `family-hub`:** push
  `release/stg` → build một lần → deploy stg tự động → một nút duyệt `PromoteToProd` → deploy prod bằng đúng gói đã chạy
  trên stg (không build lại). Không có nhánh `release/prod`.
- Tên: prod giữ tên gọn (`family-hub-user`, `family-hub-ingress-apigw`), stg thêm `-stg`
  (`family-hub-user-stg`, `family-hub-ingress-apigw-stg`); stage API Gateway là `prod`/`stg`.
- **Dữ liệu dùng chung stg và prod** (Di chốt 2026-11-23, tới lúc ra mắt): 3 bảng `family-hub-user`,
  `family-hub-user-personality`, `family-hub-user-family` nằm trong stack riêng `family-hub-data` (`data.yaml`),
  pipeline deploy trước stg. `family-hub-product-config-<stage>` vẫn riêng (khoá ký/public key khác nhau).
  Đánh đổi đã chấp nhận: code thử trên stg ghi vào dữ liệu thật. Trước khi ra mắt: `go run ./cmd/admin clear-data`.
  Khi tách lại: prod giữ tên bảng hiện tại, stg thêm `-stg`.
- Cách ly stg/prod trong cùng tài khoản: role deploy và permissions boundary của prod **liệt kê đúng 4 tên Lambda/log group**;
  của stg chỉ được `*-stg`. Bảng và role đã tách theo `-<stage>`. Test `TestStgDeployCannotTouchProd`.
  **Chưa tách được:** quyền API Gateway (`/apis/*`) vì ID API do AWS sinh, nên về lý thuyết role deploy stg sửa được API prod
  nếu template có lỗi. Chấp nhận ở MVP; tách hẳn thì dùng tài khoản riêng cho stg.
- Chung tài khoản thì chung free tier và chung hạn mức (ví dụ Lambda concurrency của tài khoản).

## 2. DynamoDB

4 bảng (đề xuất P-02, Di duyệt; BE-02 ghi "một bảng"); 3 bảng dữ liệu dùng chung stg/prod, bảng config riêng từng môi trường. Chung cho mọi bảng: on-demand, mã hoá KMS bằng khoá
AWS quản lý `aws/dynamodb` (miễn phí, Di yêu cầu bỏ khoá tự quản), PITR, deletion protection,
`DeletionPolicy: Retain`, khoá `pk` (S) + `sk` (S), TTL trên thuộc tính `expiresAt` (epoch giây).

### `family-hub-user` (family-hub-user, dùng chung)

| Item | pk | sk | Ghi chú |
| --- | --- | --- | --- |
| Hồ sơ người dùng | `USER#<userId>` | `PROFILE` | familyId, displayName, role, passwordHash (BE-03) |
| Tra cứu SĐT (duy nhất) | `PHONE#<+84...>` | `USER` | userId. Ghi bằng transaction với PROFILE để SĐT không trùng |
| Khoá đăng nhập | `PHONE#<+84...>` | `LOCK` | failedCount, lockedUntil, `expiresAt` TTL |
| Phiên / refresh token | `USER#<userId>` | `SESSION#<sessionId>` | hash của refresh token, sessionExpiresAt, `expiresAt` TTL |
| Gia đình | `FAMILY#<familyId>` | `META` / `MEMBER#<userId>` | Thành viên để admin quản lý (BE-17) |

Chi tiết chốt ở BE-03.

### `family-hub-user-personality` (dùng chung, BE-04..10, R1 BE-20..24)

Partition theo người dùng: `pk = USER#<userId>` (`store.ForUser`), kể cả người cùng gia đình cũng không thấy nhau.

| Item | sk | Ghi chú |
| --- | --- | --- |
| Chủ đề | `TOPIC#<topicId>` | tên, `color` (8 màu), `icon` (9 biểu tượng); chủ đề MVP 1 nhận mặc định khi đọc (R1-20.4). Số ghi chú/thẻ/cần ôn **đếm khi đọc** |
| Chặn trùng tên | `TOPICNAME#<tên chuẩn hoá>` | NFC + trim + chữ thường, cùng giao dịch với chủ đề (KNOW-1.1) |
| Ghi chú (đầy đủ) | `NOTE#<noteId>` | khối nén gzip (`blocksZ`), > 350 KB sau nén → 413. Tiêu đề **hoặc** nội dung là đủ (R1-29.1) |
| Ghi chú (tóm tắt) | `TNOTE#<topicId>#<createdAt UTC>#<noteId>` | tiêu đề, mô tả 160 ký tự, 2 tiêu đề mục đầu, ngày; Query giảm dần = mới nhất trước |
| Yêu thích | `NOTEFAV#<noteId>` | có item = yêu thích; tách khỏi ghi chú nên không đổi `version`, không gây 409 (R1-24) |
| Thẻ | `CARD#<topicId>#<createdAt UTC>#<cardId>` | nội dung + lịch ôn + `noteId` tuỳ chọn (đổi/gỡ được). Thứ tự khoá = thứ tự tạo → số thứ tự ổn định (R1-23.3) |
| Con trỏ thẻ | `CARDREF#<cardId>` | `topicId`, `key` (sk đầy đủ của thẻ) |
| Thẻ của ghi chú | `NCARD#<noteId>#<cardId>` | marker để đếm "N thẻ" của ghi chú; ghi cùng giao dịch khi tạo/sửa/xoá thẻ |
| Lần chấm | `REVIEW#<reviewId>` | kết quả + lịch ôn cũ để hoàn tác, TTL 30 ngày |
| Ngày ôn | `DAY#<YYYY-MM-DD>` | `count`, `good`, `again`, `newCount` (thẻ mới mở lần đầu hôm đó → trần 10 thẻ mới/ngày) |

**Chỉ mục thưa `gsi1` (R1 BE-21).** Mỗi thẻ có `gsi1pk = USER#<id>#REV#<topicId>` và
`gsi1sk = N#<createdAt>#<card>` (chưa ôn) hoặc `D#<nextReviewDate>#<card>` (đã ôn), ghi lại mỗi lần tạo, chấm, hoàn tác.
"Đến hạn hôm nay" của một chủ đề = khoảng `D#` … `D#<hôm nay>#~` (đếm bằng `Select COUNT`); "thẻ mới kế tiếp" =
đầu khoảng `N#` giới hạn theo trần còn lại. `GET /review/overview` và `GET /review/queue` dùng chung các hàm này nên tổng
luôn bằng độ dài hàng đợi (R1-21.3). Số truy vấn = 2 × số chủ đề, không phụ thuộc số thẻ (R1-21.6). Chưa đo trên AWS với
500 thẻ đến hạn; đo sau khi deploy và ghi vào đây.

Dữ liệu MVP 1 (`TCARD#…`) chuyển bằng `go run ./cmd/admin migrate-r1` (chạy lại an toàn).
Ghi nhiều item dùng `store.Transact` **chỉ trong một partition**. Khối `trap` và trường `pitfalls` hiển thị là "Note" từ R1.

### `family-hub-user-family` (dùng chung)

Partition theo gia đình: `pk = FAMILY#<familyId>` qua `store.ForFamily(identity)`.
Sự kiện `EVENT#<id>`, ước mơ `GOAL#<id>`, khoản góp `CONTRIB#<goalId>#<id>` (chỉ số tiền và ngày, không lưu ai góp, GOAL-2.3).
File phát âm MP3 của thẻ từ vựng ở `soundtext/<uuid>.mp3` (chỉ `audio/mpeg`, ≤ 5 MB; Di 27/11). Ảnh ước mơ ở bucket `family-hub-media` (data.yaml), khoá `dreams/<uuid>.jpg`; app tải lên bằng presigned POST (5 phút, chỉ JPEG, ≤ 5 MB), xem bằng presigned GET (15 phút).
`gsi1` dự phòng cho truy vấn theo ngày (BE-11).

### `family-hub-product-config-<stage>`

Schema và danh sách khoá: [CONFIG_REQUESTS.md](CONFIG_REQUESTS.md). Một partition `pk = CONFIG`, đọc bằng một Query,
cache 60 s, lỗi đọc thì dùng bản cũ hoặc mặc định (thử lại sau 5 s). Không TTL.

### Idempotency (DoD)

- Item `pk = IDEMP#<userId>`, `sk = KEY#<Idempotency-Key>` trong bảng của chính service.
- Lưu: trạng thái, hash SHA-256 của method + path + body, status + body phản hồi, `lockUntil` (30 s), TTL 7 ngày.
- Lần đầu ghi bằng `attribute_not_exists`. Gửi lại: replay phản hồi. Body khác: 422. Đang chạy: 409. 5xx: xoá khoá để thử lại.
- Không dùng cho `/auth/*` để token không bao giờ nằm trong DB. Cùng lý do, không dùng cho `POST /v1/family/members`,
  `POST /v1/family/members/{id}/reset-password` (trả mật khẩu tạm) và `POST /v1/account/password` (trả phiên mới) (BE-17).
  Gửi lại tạo thành viên trả `409 PHONE_TAKEN`; đặt lại/đổi mật khẩu gửi lại chỉ ra mật khẩu mới khác, không hại.
- Body phản hồi lưu trong bảng (đã mã hoá at rest, hết hạn sau 7 ngày) có thể chứa nội dung ghi chú.

## 3. Bảo mật

| Yêu cầu | Cách làm | Bằng chứng (test) |
| --- | --- | --- |
| S1 không secret | `.gitignore` chặn file khoá; gitleaks trong `make ci`/CodeBuild; env chỉ có tên bảng/stage | `make secrets`, `TestS1_EnvironmentHasNoSecrets`, `TestExamplesHoldNoRealLookingSecrets` |
| S2 product_config | Bảng rỗng, repository cache + mặc định an toàn, `GET /v1/config` chỉ trả dòng `public` không phải `secretRef` | `internal/platform/config`: `TestS2_PublicSubsetExcludesPrivateAndSecretRefs`, `TestDefaultsWhenTableEmptyOrUnreachable` |
| S3 secret thật | Chưa có secret nào ở lần này. Khoá ký token chờ Di chọn (CONFIG_REQUESTS: đề xuất SSM SecureString, $0) | — |
| S4 không khoá dài hạn | Lambda/CodeBuild/Pipeline dùng IAM role; Di deploy bằng SSO; account/region không có trong template | `TestS4_NoHardcodedAccountRegionOrKeys` |
| S5 IAM tối thiểu | Mỗi Lambda một role, hành động liệt kê cụ thể, permissions boundary | `TestS5_TemplateLeastPrivilege`, `TestS5_PipelineLeastPrivilege`, `TestS5_OneRolePerFunction` |
| S6 DynamoDB | KMS, PITR, deletion protection, Retain, TTL, on-demand | `TestS6_Tables` |
| S7 cách ly gia đình | Identity chỉ lấy từ context của authorizer; `store.Partition` chỉ tạo được từ Identity; cursor gắn partition | `TestS7_*` trong `authctx`, `store` |
| S8 PII/log | `logx` che theo tên trường và mẫu (SĐT, Bearer, JWT); log request chỉ có route/status/latency; lỗi 5xx trả câu chung; log 30 ngày | `internal/platform/logx`, `web`: `TestInternalErrorsAndPanicsDoNotLeak`, `TestRequestLogHasNoHeadersBodyOrConcreteIDs`, `TestS8_LogRetention30Days` |
| S9 mật khẩu | Thiết kế cho BE-03: argon2id (tham số trong product_config), so sánh hằng thời gian, phản hồi đồng đều (cùng thông điệp, cùng thời gian kể cả khi SĐT không tồn tại) | BE-03 |

### Ngoại lệ S5 (Resource có `*`), cần Di duyệt

Không có Action nào chứa `*`. Resource có `*` chỉ ở các chỗ sau, vì tên do AWS sinh hoặc phải theo tiền tố.
Test chặn mọi wildcard ngoài danh sách này.

| Nơi | Resource | Lý do |
| --- | --- | --- |
| Role Lambda | ARN của chính log group (dạng `...:log-group:<tên>:*`, lấy bằng `GetAtt`) | Tên log stream do Lambda sinh |
| Role CodeBuild | ARN log group build của chính nó | Như trên |
| Pipeline, CodeBuild, CloudFormation | `<artifact-bucket>/family-hub-<stage>/*` | Tên object artifact do CodePipeline/SAM sinh |
| Role CloudFormation | prod: 4 tên Lambda/log group cụ thể (+`:*` của chính log group đó); stg: `function:family-hub-*-stg`, `log-group:/aws/lambda/family-hub-*-stg`; cả hai: `role/family-hub-*-<stage>-role`, `table/family-hub-*-<stage>` | Role deploy quản lý mọi tài nguyên của app theo tiền tố. Role tạo ra **bắt buộc** gắn permissions boundary, nên không leo quyền được |
| Role CloudFormation | `log-group:*` chỉ cho `logs:DescribeLogGroups` | API này không hỗ trợ giới hạn theo tên |
| Role CloudFormation | `apigateway ::/apis/*`, `::/tags/*` | ID API do AWS sinh |
| Pipeline | `stack/family-hub-<stage>/*` | ARN stack có ID do AWS sinh |
| Permissions boundary | prod: log stream của 4 log group cụ thể; stg: `log-group:/aws/lambda/family-hub-*-stg:log-stream:*`; cả hai: `table/family-hub-*-<stage>` (+`/index/gsi1`) | Trần quyền chung cho mọi role của app |
| Bucket policy artifact | `Deny s3:*` khi không dùng TLS | Là lệnh cấm, không cấp quyền |
| Role `family-hub-user-family` / `-personality` + boundary | `s3:::family-hub-media/dreams/*` và `/vocab/*` (`PutObject`, `GetObject`; `vocab/*` và `soundtext/*` thêm `DeleteObject` cho role personality) | Ảnh ước mơ: tên object là UUID do server sinh. Di duyệt S3 ngày 2026-11-23: một bucket chung stg/prod, để phẳng trong `dreams/`. Xoá thẻ từ vựng, đổi/gỡ ảnh, xoá chủ đề thì xoá luôn ảnh trên S3 (Di 2026-11-26) |
| Bucket policy `family-hub-media` | `Deny s3:*` khi không dùng TLS | Là lệnh cấm |

Role CloudFormation **không có** `dynamodb:DeleteTable`: pipeline không xoá được bảng.

### Xác thực (BE-03, tự quản, không Cognito)

- **Token truy cập:** JWT EdDSA (Ed25519), hạn 1 giờ, claims `sub` (userId), `fid` (familyId), `role`, `sid`
  (session), `iss=family-hub-<stage>`, `aud=family-hub-api`, header `kid`. Token của stg không dùng được ở prod.
- **Khoá:** private key trong SSM SecureString `/family-hub/<stage>/auth/signing-key`. Chỉ `family-hub-user`
  có `ssm:GetParameter` đúng tham số đó; khoá cache 5 phút trong bộ nhớ, không log.
  Authorizer xác minh bằng public key trong `product_config` (`auth.publicKeys`), không giữ secret.
  Có `kid` nên xoay khoá được mà không làm rơi phiên.
- **Refresh token:** `<sessionId>.<secret>` ngẫu nhiên (128 bit + 256 bit). DB chỉ lưu SHA-256 của secret.
  Mỗi lần refresh đổi secret (điều kiện hash cũ). Dùng lại secret cũ: thu hồi cả phiên.
- **Phiên:** 30 ngày tuyệt đối từ lúc đăng nhập (AUTH-1.3, AUTH-1.6); access token không bao giờ vượt mốc này.
- **Mật khẩu (S9):** argon2id (thư viện `alexedwards/argon2id`, PHC string), tham số từ `product_config`
  (mặc định OWASP 19 MiB, t=2, p=1), so sánh hằng thời gian. Mỗi lần đăng nhập luôn chạy đúng một lần argon2id,
  kể cả khi SĐT không tồn tại hoặc đang bị khoá, nên thời gian phản hồi không lộ thông tin.
- **Khoá đăng nhập (AUTH-1.5):** item `PHONE#<sđt>/LOCK`, áp dụng cả cho SĐT không có tài khoản (không lộ SĐT nào tồn tại).
  Sai lần thứ 5 liên tiếp trả `AUTH_LOCKED` 15 phút; đúng mật khẩu thì xoá bộ đếm.
- **Không có đăng ký công khai (AUTH-1.7).** Tài khoản đầu tiên: `go run ./cmd/admin create-family` trên máy Di
  (mật khẩu nhập ẩn). SĐT nằm trong khoá DynamoDB `PHONE#...` (đã mã hoá at rest) để tra cứu khi đăng nhập.
- Mọi Lambda chạy 256 MB (Di chốt 2026-11-23 để tiết kiệm), kể cả `family-hub-user`: argon2id 19 MiB vừa đủ, đăng nhập chậm hơn 1024 MB một chút. `/tmp` giữ mức tối thiểu 512 MB (miễn phí).

## 4. Triển khai

- `pipeline.yaml`: deploy một lần. Push vào `release/stg` thì chạy: CodeBuild (`make ci` → `sam validate --lint` →
  `sam build` → `sam package`) → deploy stg → change set prod → **Di duyệt (PromoteToProd)** → deploy prod.
- CodeBuild arm64 (`amazonlinux-aarch64-standard:3.0`), Go tải theo `go.mod` (GOTOOLCHAIN=auto).
- Artifact S3: chỉ để chứa artifact pipeline, mã hoá, chặn public, bắt buộc TLS, xoá sau 30 ngày.
  Ảnh ước mơ (BE-13) ở bucket riêng `family-hub-media` (data.yaml).
- Hướng dẫn: [DEPLOY.md](DEPLOY.md).

## 5. Quy ước code

- Lỗi: chỉ `apierr` (danh mục trong `apierr.Catalog`; test so với OpenAPI).
- Log: chỉ `logx`. Không log body, header, SĐT, token.
- Thời gian: `clock` (Asia/Ho_Chi_Minh). Ngày `YYYY-MM-DD`, thời điểm RFC 3339 `+07:00`.
- HTTP: handler Gin; lỗi trả bằng `web.Fail(c, err)`; danh tính chỉ qua `web.Identity(c)` sau `web.RequireIdentity()`.
- Truy cập DB: chỉ qua `store` với `store.ForUser/ForFamily(web.Identity(c))`.
