# DEPLOY: hướng dẫn cho Di

Tài khoản `family-hub` (864589134711), region `ap-southeast-1`. Đăng nhập bằng SSO user `duydoan`
(`aws sso login --profile familyhub`), không dùng access key dài hạn, không dùng root.

```
push release/stg → CodeBuild (test, quét lỗ hổng + secret, đóng gói MỘT lần) → bảng dùng chung → deploy family-hub-stg (tự động)
                 → tạo change set prod → [PromoteToProd: Di bấm Approve] → deploy family-hub-prod (đúng gói đã chạy trên stg)
```

stg và prod chung một tài khoản. Tên Lambda/API: prod gọn (`family-hub-user`), stg có `-stg`.
**Dữ liệu dùng chung** stg và prod (stack `family-hub-data`: `family-hub-user`, `-user-personality`, `-user-family`);
chỉ `family-hub-product-config-stg` / `-prod` là riêng. Xoá sạch dữ liệu trước khi ra mắt:
`AWS_PROFILE=familyhub AWS_REGION=ap-southeast-1 go run ./cmd/admin clear-data` (gõ xác nhận trên terminal).

## Tài khoản đầu tiên (không có đăng ký công khai)

Chạy trong Terminal của Di (mật khẩu nhập ẩn, không qua chat). Dữ liệu dùng chung nên tạo một lần là dùng được ở cả stg và prod:

```sh
AWS_PROFILE=familyhub AWS_REGION=ap-southeast-1 go run ./cmd/admin create-family \
  -stage stg -phone <SĐT> -name "Di" -family "Nhà Di"
```

Khoá ký từng môi trường (chỉ làm một lần, giá trị không hiện): `go run ./cmd/admin keygen -stage stg` / `-stage prod`.

## 0. Chuẩn bị máy (một lần)

```sh
brew install awscli aws-sam-cli pipx
pipx install git-remote-codecommit && pipx ensurepath   # mở terminal mới sau lệnh này
aws sso login --profile familyhub
```

## 1. Repo CodeCommit (đã tạo 2026-11-23)

```sh
aws codecommit create-repository --repository-name family-hub --region ap-southeast-1 --profile familyhub
git remote add codecommit codecommit::ap-southeast-1://familyhub@family-hub
git push codecommit master
git push codecommit master:release/stg
```

## 2. Pipeline (một lần)

```sh
aws cloudformation deploy --template-file pipeline.yaml --stack-name family-hub-pipeline \
  --capabilities CAPABILITY_NAMED_IAM --region ap-southeast-1 --profile familyhub
```

Tạo pipeline `family-hub`. Lần tạo đầu tiên pipeline tự chạy một lần.

## 3. Phát hành

1. Code xong trên `master` thì đưa lên stg: `git push codecommit master:release/stg`.
2. Pipeline tự test, đóng gói, deploy **stg**, rồi dừng ở **PromoteToProd**.
3. Thử app trên stg (URL ở Outputs của stack `family-hub-stg`).
4. Thấy ổn: mở CloudFormation → stack `family-hub-prod` → **Change sets** để xem thay đổi. Chú ý:
   - có tài nguyên nào bị **Replace** hay **Remove** không, nhất là bảng DynamoDB;
   - quyền IAM có bị mở rộng không.
5. Vào CodePipeline → `family-hub` → **PromoteToProd → Review → Approve**. Đây là nút duy nhất để lên prod.

Nếu push bản mới vào `release/stg` trong lúc bản cũ đang chờ duyệt, bản cũ bị thay bằng bản mới (chế độ SUPERSEDED).

Lấy URL:

```sh
for s in family-hub-stg family-hub-prod; do
  aws cloudformation describe-stacks --stack-name $s --query "Stacks[0].Outputs[?OutputKey=='ApiUrl'].OutputValue" \
    --output text --region ap-southeast-1 --profile familyhub
done
```

## 4. Cấu hình chạy

Tạo các dòng trong `family-hub-product-config-stg` / `-prod` theo [CONFIG_REQUESTS.md](CONFIG_REQUESTS.md).
Thiếu dòng nào thì code dùng mặc định an toàn.

## 5. Quay lui

- Lỗi khi thực thi change set: CloudFormation tự quay về bản trước.
- Muốn quay về code cũ: `git revert` trên `master`, push `release/stg`, thử lại rồi Approve.
- Dữ liệu: PITR khôi phục được bảng về bất kỳ thời điểm nào trong 35 ngày, ra một bảng mới.
- Các stack đã bật chống xoá (termination protection).

## 6. Nếu deploy báo `AccessDenied`

Quyền của role CloudFormation được liệt kê tối thiểu. Nếu thiếu, gửi nguyên dòng lỗi (tên action + resource) cho Backend
để thêm đúng quyền đó vào `pipeline.yaml`. **Không** gắn `AdministratorAccess` hay `*` để chữa nhanh.

## 7. Chi phí ước tính (riêng tư, 4 người, cả stg + prod)

Khoảng $0–2/tháng:
- **Build:** CodeBuild nằm trong free tier 100 phút build/tháng.
- **Pipeline:** CodePipeline V2 có 100 phút action miễn phí/tháng.
- **Lambda, DynamoDB, API Gateway:** stg và prod dùng chung free tier của tài khoản.
