# API 與資料來源

## Extension API

所有 API 回應都使用 UTC RFC 3339 時間戳，並設定 `Cache-Control: no-store`。除內嵌靜態頁面外，API 必須帶有 `Authorization: Bearer <token>`；token 從啟動時指定的 `auth.token_file` 讀取。前端只將 token 暫存在目前分頁的 `sessionStorage`。

### `GET /extension/api/v1/summary`

回傳四個來源的快照。來源狀態為 `ok`、`stale`、`unavailable` 或 `indeterminate`。

```json
{
  "schema_version": 1,
  "generated_at": "2026-11-27T00:00:00Z",
  "sources": {
    "adguard": {"status": "ok", "observed_at": "...", "age_seconds": 5, "data": {}},
    "uptime_kuma": {"status": "ok", "observed_at": "...", "age_seconds": 15, "data": {}},
    "qts": {"status": "indeterminate", "observed_at": "...", "age_seconds": 20, "data": {}, "limitations": []},
    "qurouter": {"status": "ok", "observed_at": "...", "age_seconds": 15, "data": {"source": "uptime_kuma"}}
  }
}
```

### `GET /extension/api/v1/sources/{source}`

`source` 僅接受 `adguard`、`uptime_kuma`、`qts`、`qurouter`。不接受呼叫者提供的上游 URL 或 SSH 命令。

### `POST /extension/api/v1/refresh/{source}`

要求背景刷新，接受後回傳 `202 Accepted`。來源正在刷新時會合併為 single-flight；冷卻時間內回傳 `429` 與 `Retry-After`。

## AdGuard Home

| Endpoint | 使用資料 |
|---|---|
| `GET /control/status` | 防護狀態、版本、DNS 監聽位址 |
| `GET /control/stats` | 查詢量、封鎖量、平均處理時間 |

使用 HTTP Basic Auth。Bridge 不讀取查詢紀錄，也不變更任何 AdGuard 設定。

## Uptime Kuma

| Endpoint | 使用資料 |
|---|---|
| `GET /api/status-page/{slug}` | 頁面分組與 monitor metadata |
| `GET /api/status-page/heartbeat/{slug}` | 最新 heartbeat 與狀態 |

不使用管理用 Socket.IO API，不建立、修改或刪除 monitor。已設定的狀態頁須包含 QHora Ping、QuRouter Web、QTS、AdGuard DNS、AdGuard Web 五個 monitor。

## QTS

CGI collector 以 `POST /cgi-bin/authLogin.cgi` 登入，密碼以 Base64 放在表單內容，取得短期 `authSid` 後呼叫下列唯讀端點，最後登出。SID 不會回傳瀏覽器。

| Endpoint | 使用資料 |
|---|---|
| `/cgi-bin/management/manaRequest.cgi?subfunc=sysinfo` | 機型、韌體、運作時間、CPU、記憶體、系統溫度 |
| `/cgi-bin/disk/disk_manage.cgi?func=extra_get&extra_vol_index=1` | Volume 狀態碼與類型 |
| `/cgi-bin/disk/qsmart.cgi?func=all_hd_data` | 磁碟 SMART 摘要及溫度 |

Volume 原始狀態碼照實呈現，未知碼不推測健康狀態。SMART 只呈現摘要，不輸出完整 attributes、磁碟序號或廠牌型號。此版本**尚未收集 QPKG 狀態**，也不支援 QTS 2FA；遇到 2FA 或登入政策限制時，請停用 CGI collector 或使用明確允許的監控帳號。

### QTS SSH fallback

可選的 SSH collector 僅使用私鑰與 pinned `known_hosts`。命令固定為 `uptime`、`free`、`df -kP`、`cat /proc/mdstat`，不接受任意命令。它只提供資源、檔案系統與 RAID 原始文字摘要；不取代 QTS 的 Volume 或 SMART 資訊。請勿將交談中提供的臨時密碼寫入設定。

## QuRouter / QHora

預設從 Uptime Kuma 的 QHora Ping、QuRouter Web heartbeat 投影可用性。可選擇啟用 SSH collector，使用金鑰及 pinned `known_hosts` 執行固定唯讀命令：`uptime`、`free`、`/sbin/ip -br link`、`/usr/bin/iw dev`、`/sbin/ss -H -lntu`、`df -kP`、`findmnt`。不提供任意 shell，也不輸出防火牆規則；已知管理帳號無權讀取 `iptables`。

目前未實作 QuRouter HTTP 管理 API 的登入流程。Kuma 方式只依賴狀態頁公開 API，不會操作第三方服務或變更 monitor。

## 秘密與資料遮蔽

API token、AdGuard 密碼、QTS 密碼及 SSH 私鑰應以唯讀 secret 檔案掛載。日誌不輸出密碼、token、SID 或完整上游回應。除非另有部署層保護，請勿將 Bridge 暴露至公網。
