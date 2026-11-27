# AdGuard Home QNAP Extension

為 TS-431K／ARMv7 NAS 設計的私人唯讀監控頁。單一 Go 程式內嵌 UI，彙整 AdGuard Home、Uptime Kuma、QTS 與 QuRouter 狀態，不需要 Node.js、Docker socket 或 NAS 管理密碼進入瀏覽器。

## 功能

- 四個來源的快照頁面、資料年齡、錯誤與限制提示。
- AdGuard Home `/control/status` 與 `/control/stats`。
- Uptime Kuma 狀態頁 metadata 與 heartbeat API；不修改 monitor。
- QTS 唯讀 CGI：系統、Volume 狀態碼、SMART 摘要及磁碟溫度。
- 選用的 QTS／QuRouter SSH collector，使用固定命令、SSH key 與 pinned `known_hosts`。
- Bearer token 保護 API；TTL cache、single-flight、refresh cooldown、timeout 與回應大小限制。
- Linux ARMv7 單一 binary；Docker 部署範例限制 48 MB 記憶體。

## 不包含的功能

- 不讀取 AdGuard 查詢紀錄、不修改任何來源設定。
- 不建立或管理 Uptime Kuma monitors。
- QTS QPKG 狀態尚未實作；QTS 2FA 登入不支援。
- 不接受任意 SSH 命令；不提供 QuRouter HTTP 管理 API 操作。
- 不推測未知的 QTS Volume 狀態碼，也不把 SMART 摘要當成完整診斷。

## 設定與執行

複製 [config.example.yaml](config.example.yaml)，設定各服務 URL、帳號與 secret 檔案路徑。`auth.token_file` 必須至少包含 32 字元的隨機 token；AdGuard 與 QTS 密碼分別放在唯讀檔案，不能直接寫入 YAML。

```powershell
$env:BRIDGE_CONFIG = "config.yaml"
go run ./cmd/extension -config $env:BRIDGE_CONFIG
```

開啟 `http://<bridge-host>:8787/extension/`，輸入 Bridge token。使用自簽 TLS 時，請設定 QTS CA 檔案。QTS 或 QuRouter SSH 預設停用；啟用前需準備專用 key 和可信任的 `known_hosts`。

## Docker 部署

`deploy/extension.compose.yaml` 是 Extension 部署範例，使用 secrets、唯讀檔案系統、無額外 capabilities、48 MB memory limit，並將 port 綁定到指定的 Tailscale IP。先依 `deploy/Dockerfile` 建置適合 NAS 架構的映像，再依 `deploy/extension/config.example.yaml` 建立設定。請先確認 secret 路徑、NAS 網路路由與 Tailscale 位址再啟動。

## 開發與驗證

```sh
go test ./...
go vet ./...
GOOS=linux GOARCH=arm GOARM=7 go build ./cmd/extension
```

可選實機唯讀整合測試需明確設定 `BRIDGE_LIVE=1` 及 `BRIDGE_AGH_*`、`BRIDGE_KUMA_*`、`BRIDGE_QTS_*` 環境變數；測試不會修改來源服務。測試內容見 `internal/bridge/live_integration_test.go`。

## 文件

- [API 與資料來源](docs/API.md)
- [架構](docs/ARCHITECTURE.md)
- [變更紀錄](docs/HISTORY.md)
- [Uptime Kuma 狀態頁重建工具](legacy/uptime-kuma-status-page/README.md)

此程式是唯讀監控橋接器，不是來源服務管理介面。即使 API 有 token 保護，也應放在可信任的 LAN／Tailscale 網路，並由 TLS reverse proxy 或受保護的內部入口提供存取。
