# family-hub (backend)

Backend của Family Hub: Go + Gin trên AWS Lambda, API Gateway (HTTP API), DynamoDB.
Đặc tả: [BACKEND_TICKETS.md](BACKEND_TICKETS.md). Quyết định kỹ thuật: [docs/BACKEND_BRIEF.md](docs/BACKEND_BRIEF.md).

## Cấu trúc

```
api/openapi.yaml          Hợp đồng API (BE-01), nguồn sự thật cho Frontend
cmd/<function>/main.go    Điểm vào của từng Lambda
internal/platform/...     Nền dùng chung: web (Gin + adapter Lambda), log che PII, lỗi {code,message},
                          store cách ly gia đình, idempotency, product_config, múi giờ
internal/<service>/...    Code nghiệp vụ của từng service
template.yaml             Stack ứng dụng (SAM/CloudFormation)
pipeline.yaml             CodeCommit -> CodePipeline -> CodeBuild -> CloudFormation
buildspec.yml             Lệnh CodeBuild chạy
docs/                     BACKEND_BRIEF, CONFIG_REQUESTS, DEPLOY, PO_PROPOSALS
```

| Lambda | Phụ trách |
| --- | --- |
| `family-hub-user` | Tài khoản, đăng nhập, `GET /v1/config` |
| `family-hub-user-authorizer` | Lambda authorizer của API Gateway: chỉ xác minh token |
| `family-hub-user-personality` | Dữ liệu riêng từng người: chủ đề, ghi chú, thẻ, ôn tập |
| `family-hub-user-family` | Dữ liệu chung cả nhà: sự kiện, ước mơ, câu động lực, Dashboard |
| `family-hub-event-worker` | Hoãn (thông báo chưa làm ở MVP) |

## Lệnh

```sh
make ci      # gofmt, go vet, test (race), govulncheck, gitleaks — giống hệt CodeBuild
make build   # build 4 binary linux/arm64 vào bin/
```

Không có lệnh deploy trong repo. Di deploy theo [docs/DEPLOY.md](docs/DEPLOY.md).

## Quy tắc bảo mật (tóm tắt, chi tiết trong BACKEND_BRIEF)

- Không secret trong repo, IaC, biến môi trường, log, CI. Không khoá AWS dài hạn.
- Cấu hình chạy nằm trong bảng `family-hub-product-config-<stage>`, Di quản lý; xin thêm giá trị qua
  [docs/CONFIG_REQUESTS.md](docs/CONFIG_REQUESTS.md).
- `familyId`/`userId` chỉ lấy từ token đã xác thực, không bao giờ từ path/body/query.
- Chỉ log qua `internal/platform/logx` (tự che SĐT, mật khẩu, token, nội dung ghi chú).
