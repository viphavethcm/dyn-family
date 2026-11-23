# DEPLOY: hướng dẫn cho Di

Backend agent không chạy deploy. Mọi lệnh dưới đây do Di chạy bằng profile **SSO** của mình
(không tạo access key dài hạn). Region `ap-southeast-1`. Thay `<profile>` bằng tên profile SSO.

## 0. Chuẩn bị máy (một lần)

```sh
brew install awscli aws-sam-cli
pipx install git-remote-codecommit        # hoặc: pip3 install --user git-remote-codecommit
aws configure sso --profile <profile>     # đăng nhập IAM Identity Center
aws sso login --profile <profile>
```

## 1. Tạo repo CodeCommit và đẩy code

```sh
aws codecommit create-repository --repository-name family-hub \
  --repository-description "Family Hub backend" --region ap-southeast-1 --profile <profile>

cd family-hub-be
git remote add codecommit codecommit::ap-southeast-1://<profile>@family-hub
git push codecommit master
```

Nếu tài khoản không tạo được repo CodeCommit, báo Backend để đổi nguồn (ví dụ GitHub qua CodeConnections).

## 2. Tạo pipeline (một lần cho mỗi môi trường)

```sh
aws cloudformation deploy \
  --template-file pipeline.yaml \
  --stack-name family-hub-pipeline-prod \
  --capabilities CAPABILITY_NAMED_IAM \
  --parameter-overrides Stage=prod RepositoryName=family-hub BranchName=release/prod \
      RequireManualApproval=true NotificationEmail=<email-của-Di-hoặc-để-trống> \
  --region ap-southeast-1 --profile <profile>
```

Nếu có email: mở hộp thư và bấm **Confirm subscription** của SNS.
Nên bật chống xoá: `aws cloudformation update-termination-protection --enable-termination-protection --stack-name family-hub-pipeline-prod ...`.

## 3. Phát hành

```sh
git push codecommit master:release/prod
```

Pipeline tự chạy: Source → Build (test, quét secret, đóng gói) → tạo change set.

Ở bước **ReviewChangeSet**, mở CloudFormation → stack `family-hub-prod` → Change sets và xem thay đổi. Cần đặc biệt chú ý:
- có tài nguyên nào bị **Replace** hay **Remove** không, nhất là bảng DynamoDB;
- quyền IAM có bị mở rộng không.

Thấy ổn thì bấm Approve trong CodePipeline. Lần đầu sẽ tạo stack `family-hub-prod`.

Lấy URL API để gửi Frontend:

```sh
aws cloudformation describe-stacks --stack-name family-hub-prod \
  --query "Stacks[0].Outputs" --region ap-southeast-1 --profile <profile>
```

Bật chống xoá cho stack app luôn (giống bước 2). Các bảng đã có deletion protection và `Retain`.

## 4. Cấu hình chạy

Tạo các dòng trong `family-hub-product-config-prod` theo [CONFIG_REQUESTS.md](CONFIG_REQUESTS.md).
Thiếu dòng nào thì code dùng mặc định an toàn.

## 5. Quay lui

- Lỗi khi thực thi change set: CloudFormation tự quay về bản trước.
- Muốn quay về code cũ: `git revert` rồi push `release/prod`, duyệt change set như thường.
- Dữ liệu: PITR khôi phục được bảng về bất kỳ thời điểm nào trong 35 ngày, ra một bảng mới.

## 6. Môi trường `stg` (cùng tài khoản với prod)

Tạo pipeline thứ hai, nghe nhánh `release/stg`, **không** có bước duyệt:

```sh
aws cloudformation deploy \
  --template-file pipeline.yaml \
  --stack-name family-hub-pipeline-stg \
  --capabilities CAPABILITY_NAMED_IAM \
  --parameter-overrides Stage=stg RepositoryName=family-hub BranchName=release/stg \
      RequireManualApproval=false NotificationEmail=<email-hoặc-để-trống> \
  --region ap-southeast-1 --profile <profile>
```

Phát hành lên stg: `git push codecommit master:release/stg`. Sau đó stack `family-hub-stg` tạo các tài nguyên có hậu tố `-stg`
(Lambda `family-hub-user-stg`…, API `family-hub-ingress-apigw-stg`, bảng `family-hub-*-stg`). Dữ liệu stg và prod tách riêng.
Quy trình đề xuất: `master` → `release/stg` (thử) → `release/prod` (duyệt).

## 7. Nếu deploy báo `AccessDenied`

Quyền của role CloudFormation/CodePipeline được liệt kê tối thiểu và chưa chạy thử trên tài khoản thật.
Nếu lần đầu thiếu quyền, gửi nguyên dòng lỗi (tên action + resource) cho Backend để thêm đúng quyền đó vào
`pipeline.yaml`. **Không** gắn `AdministratorAccess` hay `*` để chữa nhanh.

## 8. Chi phí ước tính (riêng tư, 4 người)

Khoảng $0–1/tháng: hầu hết nằm trong free tier. KMS dùng khoá AWS quản lý, không mất phí khoá.
CodeBuild có 100 phút build miễn phí mỗi tháng.
