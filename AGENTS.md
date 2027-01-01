# AIClean 仓库工作须知

## 项目结构
- `aiclean/` 是 Go 项目根（module aiclean），仓库根是上级目录
- 前端源码 `aiclean/web/src/`，打包产物 `aiclean/web/index.html` 被 gitignore 但 go:embed 需要——**构建/测试前必须先 `go run pack.go`**

## 发版流程（CI 全自动，但有两个手动前置）
1. 改 `aiclean/VERSION`（版本号唯一来源）
2. **同步 `aiclean/versioninfo.json`**（Major/Minor/Patch + FileVersion/ProductVersion 四处），否则 `TestVersionFilesAligned` 在 CI 挂掉——本地 build.ps1 会自动同步，所以先本地构建一次再提交最省事
3. `git tag vX.Y.Z && git push origin vX.Y.Z` → GitHub Actions 自动测试+构建+发 Release

## 测试
- Go: `go test ./...`（在 aiclean/ 下）
- 前端: `node web/test/logic.test.js`
- 测试里盘符存在性/卷级隔离都走注入，不要依赖本机真实盘符布局

## 已知设计取舍（不要当 bug 修）
- 隔离区分卷：`X:\$AIClean.QAR` 优先，卷根不可写回退中央 store
- 迁移复制保留文件属性但不搬 ACL/ADS；树内 symlink 丢弃；OneDrive 云占位跳过
- 重复文件检测是头尾 4MB 指纹启发式，结果必须人工确认（不进一键清理）
