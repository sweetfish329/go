# 任意囲碁エンジン接続プロトコル仕様

`kifu_store` はブラウザからユーザーのエンジンエンドポイントへ直接接続し、分析結果の軽量 JSON だけをバックエンドへ送って SGF にマージ保存します。

> **注記**: エンジン本体のホスティング（ローカル PC、自宅サーバー、クラウド GPU 等）はユーザー任意の環境で用意してください。

---

## 対応する 4 つの接続方式

### 1. `katago_ws` — KataGo Analysis Engine (WebSocket) 【最推奨】
`websocketd` や `websocat` などで `katago analysis` の `stdin` / `stdout` をそのまま公開したエンドポイントに接続します。

```bash
# 例: websocketd
websocketd --port=8080 katago analysis -config analysis.cfg -model model.bin.gz

# 例: websocat
websocat -t -s 127.0.0.1:8080 exec:"katago analysis -config analysis.cfg -model model.bin.gz"
```

- **リクエスト**: KataGo 公式 1 行 JSON（`analyzeTurns` / `moves` / `initialStones` / `maxVisits` 等）
- **中断**: `{ "id": "...", "action": "terminate_all" }` を送信後にクローズ
- **認証トークン（任意）**: クエリパラメータ（既定 `?token=...`）として付与

### 2. `gtp_ws` — 汎用 GTP (WebSocket)
`websocketd` / `websocat` などで `katago gtp` / `leelaz` 等の GTP エンジンを公開したエンドポイントに接続します。

```bash
websocketd --port=8080 katago gtp -config gtp.cfg -model model.bin.gz
```

- 接続時に `list_commands` を送信し、`kata-analyze` / `lz-analyze` を自動判別します。
- `winrate` のスケール（`0..1` 小数 / `0..10000` 整数）を自動吸収します。
- 検索終了は改行（`\n`）送信で行います。

### 3. `katago_http` — KataGo Analysis (HTTP REST)
`POST` で JSON クエリを受け付ける HTTP ラッパーや `goban-app/katago-server` に対応します。

- 応答は単一 JSON / JSON 配列 / NDJSON のいずれも解釈します。
- `moves` 形式は詳細設定から `[["B","Q16"], ...]`（公式形式）と `["Q16", ...]`（`goban-app/katago-server` 形式）を切替可能です。
- `move` / `moveCoord` および `scoreLead` / `scoreMean` の差異を自動吸収します。

### 4. `katagui_http` — KataGUI / `select-move` (HTTP REST)
`hauensteina/katago-server` 等の `/select-move/<bot>` 互換エンドポイントに対応します。

- リクエスト: `{ "board_size": 19, "moves": ["R4", "D16"] }`
- レスポンス: `{ "moves": [{ "move": "C3", "prob": 0.45 }], "winprob": 0.52, "scoreLead": 2.5 }`

---

## ブラウザ直結時の CORS / セキュリティ要件

- **HTTP エンドポイント**:
  - `Access-Control-Allow-Origin`: `kifu_store` のオリジン
  - `Access-Control-Allow-Headers`: `Content-Type, Authorization`
  - HTTPS サイトから `http://127.0.0.1` / `http://localhost` へ繋ぐ場合: `Access-Control-Allow-Private-Network: true`
- **認証トークン**:
  - HTTP: `Authorization: Bearer <token>`
  - WebSocket: `?<wsTokenQueryParam>=<token>`（ブラウザ `WebSocket` API は任意ヘッダ送信不可のため）
- **LAN / リモート公開**:
  - HTTPS サイトから `127.0.0.1` 以外のマシンへ直接接続する場合は `https://` / `wss://` が必要です。
