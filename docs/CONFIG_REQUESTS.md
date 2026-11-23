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

## Chờ Di quyết (cho BE-03, chưa dùng ở lần này)

Đăng nhập cần một khoá ký token. Di đã hỏi bỏ KMS và để secret trong DynamoDB: Backend **không đề xuất**
(ai đọc được bảng, bản backup PITR hoặc export là giả được token của mọi gia đình; trái S3).
Các phương án, cần Di chọn trước khi làm BE-03:

| Phương án | Secret nằm ở đâu | Chi phí/tháng | Ghi chú |
| --- | --- | --- | --- |
| **A (đề xuất)** SSM Parameter Store SecureString, khoá Ed25519 | SSM, mã hoá bằng `aws/ssm` | $0 | Di tạo tay; chỉ `family-hub-user` đọc được. Authorizer chỉ cần public key (để trong product_config, `public`/`private` tuỳ ý, không bí mật) |
| B KMS asymmetric key (ECC_NIST_P256) | Không có secret: khoá không rời KMS | ~$1 + $0.15/10k lần ký | Mạnh nhất, ký chỉ khi login/refresh |
| C Cognito User Pool | AWS giữ | $0 tới 10k MAU | Khoá 5 lần/15 phút (AUTH-1.5) khó kiểm soát đúng như UAC |

Các giá trị BE-03 dự kiến cần (sẽ chốt trong ticket đó):

| Tên | Dùng cho | Kiểu | Có bí mật không | Giá trị mặc định đề xuất | Ticket cần |
| --- | --- | --- | --- | --- | --- |
| `auth.signingKeyParam` | Tên SSM parameter chứa private key (phương án A) | secretRef, private | Tham chiếu, không chứa secret | `/family-hub/prod/auth/signing-key` | BE-03 |
| `auth.publicKey` | Public key Ed25519 (base64) để authorizer xác minh | string, private | Không | (Di sinh cùng private key) | BE-03 |
| `auth.argon2.memoryKiB` | Tham số argon2id (đo thử trên Lambda) | int, private | Không | `65536` | BE-03 |
| `auth.argon2.iterations` | Như trên | int, private | Không | `3` | BE-03 |
| `auth.argon2.parallelism` | Như trên | int, private | Không | `1` | BE-03 |
| `auth.accessTokenTtl` | Hạn access token | duration, private | Không | `1h` | BE-03 |

Khoá 5 lần sai / 15 phút và phiên 30 ngày là con số trong UAC, để cố định trong code, không đưa vào bảng.
