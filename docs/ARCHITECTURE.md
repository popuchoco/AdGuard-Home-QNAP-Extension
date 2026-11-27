# 架構

## 執行模型

Extension 是單一 Go 程式，使用 `embed` 將 HTML、CSS、JavaScript 打包。瀏覽器只呼叫 Bridge，不接觸來源服務的密碼。Bridge 以背景 worker 定期更新四種快照，API handler 從記憶體快取回應，避免頁面請求同步等待慢速 NAS 或路由器。

```mermaid
flowchart LR
  B[Browser] -->|Bearer token| API[Go Bridge]
  API --> C[(Memory cache)]
  W[Bounded workers] --> A[AdGuard collector]
  W --> U[Uptime Kuma collector]
  W --> Q[QTS CGI and optional SSH]
  W --> R[QuRouter Kuma projection and optional SSH]
  A --> AG[AdGuard Home]
  U --> UK[Uptime Kuma status page API]
  Q --> NAS[QTS]
  R --> QR[QuRouter]
  A --> C
  U --> C
  Q --> C
  R --> C
```

## 快取與失敗處理

- 每個來源各自收集，避免某一服務異常拖慢其他來源。
- single-flight 避免同一來源重複刷新；手動刷新有 cooldown。
- 來源失敗時，在最大 stale 年齡內保留最後成功快照並標示 `stale`；超過期限則標示 `unavailable`。
- 上游請求有逾時與 response size 上限。日誌和 API 錯誤不回傳密碼、token、SID 或完整上游回應。
- AdGuard 狀態與統計、Kuma heartbeat、QTS 系統和儲存、SSH RAID 探測使用各自的快取週期。

## QTS collector

CGI collector 取得短期 `authSid` 後，只呼叫設定好的系統資訊、Volume 與 SMART 唯讀 endpoint，完成後登出。輸出保留 Volume 原始狀態碼；SMART 僅提供摘要與溫度，不輸出完整 attributes 或磁碟識別資訊。

可選 SSH fallback 僅執行固定的 `uptime`、`free`、`df -kP`、`cat /proc/mdstat`。它可補充 RAID 原始摘要，並不提供 QPKG、Volume 或 SMART collector。QPKG 尚未實作，2FA 登入尚未支援。未知韌體狀態碼不轉譯為健康結論。

## Uptime Kuma 與 QuRouter

Uptime Kuma 使用狀態頁資料與 heartbeat API，不使用管理 Socket.IO，也不建立或修改 monitors。QuRouter 預設是 Kuma 中 QHora Ping、QuRouter Web 的可用性投影；啟用選用 SSH collector 後，才會附加路由器資源摘要。

QuRouter SSH 只接受 key authentication 並驗證 pinned `known_hosts`，執行固定命令，不接受呼叫端傳入 shell。沒有實作 QuRouter HTTP 管理 API 登入或設定操作。

## 部署邊界

建議只在可信任的 LAN／Tailscale 網路提供 Bridge，並在需要時由 TLS reverse proxy 終止 TLS。Docker 範例限制記憶體、使用唯讀檔案系統、移除 capabilities，並以 secrets 掛載密碼與 token。SSH 私鑰及 known_hosts 也以唯讀掛載方式提供。
