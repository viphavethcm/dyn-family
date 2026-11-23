# CONFIG_REQUESTS: giá trị cần Di tạo trong `product_config`

Bảng: `family-hub-product-config-<stage>` (ví dụ `family-hub-product-config-prod`). IaC chỉ tạo bảng rỗng.
Code có mặc định an toàn cho mọi khoá: thiếu khoá hoặc sai kiểu thì dùng mặc định, không lỗi.
Code cache giá trị 60 giây, nên sửa trong bảng sẽ có hiệu lực sau tối đa 1 phút.

## Schema một dòng

| Thuộc tính | Kiểu DynamoDB | Ý nghĩa |
| --- | --- | --- |
| `pk` | S | Luôn là `CONFIG` |
| `sk` | S | Tên khoá, ví dụ `idempotency.ttlHours` |
| `value` | S | Giá trị dạng chữ (số cũng ghi dạng chữ: `"168"`) |
| `valueType` | S | `string` \| `int` \| `bool` \| `duration` (Go, ví dụ `15m`) \| `json` \| `secretRef` |
| `visibility` | S | `public` (trả qua `GET /v1/config`) \| `private`. Thiếu = `private` |
| `version` | N | Tăng 1 mỗi lần Di sửa |
| `updatedAt` | S | RFC 3339, ví dụ `2026-11-23T09:00:00+07:00` |
| `description` | S | Ghi chú cho Di |

**Không bao giờ** ghi secret vào bảng này. Dòng `secretRef` chỉ chứa *tên/ARN* của SSM SecureString hoặc
Secrets Manager do Di tự tạo; dòng `secretRef` không bao giờ được trả ra `GET /v1/config` dù đặt `public`.

## Giá trị cần tạo

| Tên | Dùng cho | Kiểu | Có bí mật không | Giá trị mặc định đề xuất | Ticket cần |
| --- | --- | --- | --- | --- | --- |
| `idempotency.ttlHours` | Thời gian giữ khoá `Idempotency-Key` (outbox offline của app gửi lại trong khoảng này vẫn không trùng). Code chặn trong [24, 720] | int, private | Không | `168` (7 ngày) | BE-02 |

Ví dụ tạo bằng AWS CLI (Di chạy bằng profile SSO của mình):

```sh
aws dynamodb put-item --table-name family-hub-product-config-prod --item '{
  "pk": {"S": "CONFIG"}, "sk": {"S": "idempotency.ttlHours"},
  "value": {"S": "168"}, "valueType": {"S": "int"}, "visibility": {"S": "private"},
  "version": {"N": "1"}, "updatedAt": {"S": "2026-11-23T09:00:00+07:00"},
  "description": {"S": "Giữ Idempotency-Key 7 ngày"}}'
```

## BE-03: đăng nhập (Di chọn SSM SecureString, 2026-11-23)

Secret duy nhất là **khoá ký token Ed25519**, nằm ở SSM SecureString `/family-hub/<stage>/auth/signing-key`
(mã hoá bằng khoá AWS quản lý `aws/ssm`, $0). Tạo bằng `go run ./cmd/admin keygen -stage <stage>`: công cụ sinh khoá
và ghi thẳng vào SSM, không in giá trị. Chỉ `family-hub-user` đọc được tham số này. Authorizer chỉ dùng public key.

| Tên | Dùng cho | Kiểu | Có bí mật không | Giá trị mặc định đề xuất | Ticket cần |
| --- | --- | --- | --- | --- | --- |
| `auth.publicKeys` | Public key để authorizer xác minh token (kid → base64). `keygen` tự ghi | json, private | Không | (do `keygen` tạo) | BE-03 |
| `auth.signingKeyParam` | Tên SSM parameter chứa khoá ký. `keygen` tự ghi | secretRef, private | Tham chiếu, không chứa secret | `/family-hub/<stage>/auth/signing-key` | BE-03 |
| `auth.accessTokenTtl` | Hạn access token | duration, private | Không | `1h` | BE-03 |
| `auth.argon2.memoryKiB` | argon2id (S9) | int, private | Không | `19456` (OWASP) | BE-03 |
| `auth.argon2.iterations` | argon2id | int, private | Không | `2` | BE-03 |
| `auth.argon2.parallelism` | argon2id | int, private | Không | `1` | BE-03 |

Thiếu các dòng `auth.accessTokenTtl` và `auth.argon2.*` thì code dùng mặc định ở trên; Di không bắt buộc phải tạo.
Đổi tham số argon2 chỉ áp dụng cho mật khẩu băm sau đó (hash lưu kèm tham số).
Xoay khoá: `keygen -stage <stage> -rotate`. Public key cũ vẫn được giữ để token đang dùng không bị từ chối.

Khoá 5 lần sai / 15 phút và phiên 30 ngày là con số trong UAC, để cố định trong code, không đưa vào bảng.
