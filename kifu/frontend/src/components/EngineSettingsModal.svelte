<script lang="ts">
  import { onMount } from 'svelte';
  import { auth } from '../lib/auth.svelte';
  import {
    parseExtraConfig,
    testEngineConnection,
    type ConnectionTestResult,
    type EngineExtraConfig,
    type EngineProfile,
    type EngineType
  } from '../lib/engineClient';

  let { onClose, onUpdated } = $props<{
    onClose: () => void;
    onUpdated?: (profiles: EngineProfile[]) => void;
  }>();

  let profiles = $state.raw<EngineProfile[]>([]);
  let loading = $state(true);
  let saving = $state(false);
  let error = $state<string | null>(null);
  let notice = $state<string | null>(null);

  // Edit / Create form state
  let mode = $state<'list' | 'form'>('list');
  let editingId = $state<string | null>(null);
  let hasStoredToken = $state(false);
  let name = $state('');
  let engineType = $state<EngineType>('katago_ws');
  let endpointUrl = $state('');
  let authToken = $state('');
  let clearToken = $state(false);
  let defaultVisits = $state(200);
  let maxCandidates = $state(5);
  let isDefault = $state(false);

  // Extra config fields
  function getDefaultPerspective(t: EngineType): 'BLACK' | 'SIDETOMOVE' {
    return t === 'katago_ws' || t === 'katago_http' ? 'BLACK' : 'SIDETOMOVE';
  }

  let rules = $state('japanese');
  let reportWinratesAs = $state<'BLACK' | 'SIDETOMOVE' | 'WHITE'>('BLACK');
  let perspectiveTouched = $state(false);
  let gtpTimeSec = $state(2);
  let gtpCommand = $state<'auto' | 'kata-analyze' | 'lz-analyze'>('auto');
  let httpMovesFormat = $state<'pairs' | 'flat'>('pairs');
  let wsTokenQueryParam = $state('token');
  let showAdvanced = $state(false);

  // Connection test state
  let testing = $state(false);
  let testResult = $state<ConnectionTestResult | null>(null);

  const ENGINE_META: Record<
    EngineType,
    { label: string; placeholder: string; hint: string }
  > = {
    katago_ws: {
      label: 'KataGo Analysis (WebSocket)',
      placeholder: 'ws://127.0.0.1:8080',
      hint: 'websocketd / websocat 等で `katago analysis` の stdin/stdout を公開した URL（最速・並列バッチ対応）'
    },
    gtp_ws: {
      label: '汎用 GTP (WebSocket)',
      placeholder: 'ws://127.0.0.1:8080',
      hint: 'websocketd / websocat 等で `katago gtp` / `leelaz` を公開した URL（kata-analyze / lz-analyze 自動判別）'
    },
    katago_http: {
      label: 'KataGo Analysis (HTTP REST)',
      placeholder: 'http://127.0.0.1:2718/api/v1/analysis',
      hint: 'KataGo Analysis JSON API または goban-app/katago-server 互換エンドポイント（CORS 必須）'
    },
    katagui_http: {
      label: 'KataGUI / select-move (HTTP)',
      placeholder: 'http://127.0.0.1:5000/select-move/katago',
      hint: 'hauensteina/katago-server 互換エンドポイント（勝率・目差・候補手対応、PV 非対応）'
    }
  };

  function getTypeLabel(t: EngineType): string {
    return ENGINE_META[t]?.label || t;
  }

  async function loadProfiles() {
    loading = true;
    error = null;
    try {
      const res = await auth.fetchWithAuth('/api/engine-profiles');
      if (!res.ok) {
        const data = await res.json().catch(() => ({}));
        throw new Error(data.error || 'エンジン設定の取得に失敗しました');
      }
      profiles = await res.json();
      onUpdated?.(profiles);
    } catch (err: any) {
      error = err.message || 'エンジン設定の読み込みに失敗しました';
    } finally {
      loading = false;
    }
  }

  onMount(() => {
    loadProfiles();
  });

  function resetForm() {
    editingId = null;
    hasStoredToken = false;
    name = '';
    engineType = 'katago_ws';
    endpointUrl = '';
    authToken = '';
    clearToken = false;
    defaultVisits = 200;
    maxCandidates = 5;
    isDefault = profiles.length === 0;
    rules = 'japanese';
    reportWinratesAs = getDefaultPerspective('katago_ws');
    perspectiveTouched = false;
    gtpTimeSec = 2;
    gtpCommand = 'auto';
    httpMovesFormat = 'pairs';
    wsTokenQueryParam = 'token';
    showAdvanced = false;
    testResult = null;
    error = null;
    notice = null;
  }

  function startCreate() {
    resetForm();
    mode = 'form';
  }

  function startEdit(profile: EngineProfile) {
    resetForm();
    editingId = profile.id;
    hasStoredToken = !!profile.has_auth_token;
    name = profile.name;
    engineType = profile.engine_type;
    endpointUrl = profile.endpoint_url;
    defaultVisits = profile.default_visits || 200;
    maxCandidates = profile.max_candidates || 5;
    isDefault = profile.is_default;
    const extra = parseExtraConfig(profile.extra_config);
    rules = extra.rules || 'japanese';
    reportWinratesAs = extra.reportWinratesAs || getDefaultPerspective(profile.engine_type);
    perspectiveTouched = true;
    gtpTimeSec = extra.gtpTimeSec || 2;
    gtpCommand = extra.gtpCommand || 'auto';
    httpMovesFormat = extra.httpMovesFormat || 'pairs';
    wsTokenQueryParam = extra.wsTokenQueryParam || 'token';
    mode = 'form';
  }

  function startDuplicate(profile: EngineProfile) {
    startEdit(profile);
    editingId = null;
    hasStoredToken = false;
    name = `${profile.name} (コピー)`;
    isDefault = false;
    // Do not copy auth tokens when duplicating to avoid leaking credentials to a different URL
    authToken = '';
    clearToken = false;
    notice = 'セキュリティ保護のため、認証トークンは複製されません。必要な場合は再入力してください。';
  }

  function buildDraftProfile(): EngineProfile {
    const extra: EngineExtraConfig = {
      rules,
      reportWinratesAs,
      gtpTimeSec: Number(gtpTimeSec) || 2,
      gtpCommand,
      httpMovesFormat,
      wsTokenQueryParam: wsTokenQueryParam.trim() || 'token'
    };
    return {
      id: editingId || 'draft',
      name: name.trim(),
      engine_type: engineType,
      endpoint_url: endpointUrl.trim(),
      auth_token:
        clearToken
          ? ''
          : authToken || (editingId ? profiles.find((p) => p.id === editingId)?.auth_token || '' : ''),
      default_visits: Number(defaultVisits) || 200,
      max_candidates: Number(maxCandidates) || 5,
      extra_config: JSON.stringify(extra),
      is_default: isDefault
    };
  }

  async function handleTestConnection() {
    if (!endpointUrl.trim()) {
      error = '接続先 URL を入力してください。';
      return;
    }
    testing = true;
    testResult = null;
    error = null;
    try {
      const draft = buildDraftProfile();
      testResult = await testEngineConnection(draft);
    } finally {
      testing = false;
    }
  }

  async function handleSave(e: Event) {
    e.preventDefault();
    if (!name.trim() || !endpointUrl.trim()) {
      error = 'プロファイル名と接続先 URL を入力してください。';
      return;
    }

    saving = true;
    error = null;
    notice = null;
    try {
      const extra: EngineExtraConfig = {
        rules,
        reportWinratesAs,
        gtpTimeSec: Number(gtpTimeSec) || 2,
        gtpCommand,
        httpMovesFormat,
        wsTokenQueryParam: wsTokenQueryParam.trim() || 'token'
      };
      const payload = {
        name: name.trim(),
        engine_type: engineType,
        endpoint_url: endpointUrl.trim(),
        auth_token: authToken,
        clear_token: clearToken,
        default_visits: Math.max(1, Math.min(100000, Number(defaultVisits) || 200)),
        max_candidates: Math.max(1, Math.min(10, Number(maxCandidates) || 5)),
        extra_config: JSON.stringify(extra),
        is_default: isDefault
      };

      const url = editingId ? `/api/engine-profiles/${editingId}` : '/api/engine-profiles';
      const method = editingId ? 'PUT' : 'POST';
      const res = await auth.fetchWithAuth(url, {
        method,
        body: JSON.stringify(payload)
      });
      const data = await res.json().catch(() => ({}));
      if (!res.ok) {
        throw new Error(data.error || 'エンジン設定の保存に失敗しました');
      }

      notice = editingId ? 'エンジン設定を更新しました' : 'エンジンを追加しました';
      await loadProfiles();
      mode = 'list';
    } catch (err: any) {
      error = err.message || '保存に失敗しました';
    } finally {
      saving = false;
    }
  }

  async function handleSetDefault(profile: EngineProfile) {
    if (profile.is_default) return;
    error = null;
    notice = null;
    try {
      const res = await auth.fetchWithAuth(`/api/engine-profiles/${profile.id}`, {
        method: 'PUT',
        body: JSON.stringify({
          name: profile.name,
          engine_type: profile.engine_type,
          endpoint_url: profile.endpoint_url,
          default_visits: profile.default_visits,
          max_candidates: profile.max_candidates,
          extra_config: profile.extra_config || '{}',
          is_default: true
        })
      });
      if (!res.ok) {
        const data = await res.json().catch(() => ({}));
        throw new Error(data.error || 'デフォルト設定の変更に失敗しました');
      }
      notice = `「${profile.name}」をデフォルトに設定しました`;
      await loadProfiles();
    } catch (err: any) {
      error = err.message;
    }
  }

  async function handleDelete(profile: EngineProfile) {
    if (!confirm(`エンジン「${profile.name}」を削除してもよろしいですか？`)) return;
    error = null;
    notice = null;
    try {
      const res = await auth.fetchWithAuth(`/api/engine-profiles/${profile.id}`, {
        method: 'DELETE'
      });
      if (!res.ok) {
        const data = await res.json().catch(() => ({}));
        throw new Error(data.error || '削除に失敗しました');
      }
      notice = `「${profile.name}」を削除しました`;
      await loadProfiles();
    } catch (err: any) {
      error = err.message;
    }
  }

  function handleKeyDown(e: KeyboardEvent) {
    if (e.key === 'Escape') {
      if (mode === 'form') {
        mode = 'list';
      } else {
        onClose();
      }
    }
  }

  function handleBackdropClick(e: MouseEvent) {
    if (e.target === e.currentTarget) {
      onClose();
    }
  }
</script>

<svelte:window onkeydown={handleKeyDown} />

<div class="modal-backdrop animate-fade-in" onclick={handleBackdropClick} role="presentation">
  <div class="modal-content nm-modal" role="dialog" aria-modal="true" aria-labelledby="engine-modal-title" tabindex="-1">
    <div class="modal-header">
      <div class="modal-header-row">
        <span id="engine-modal-title" class="modal-title font-mincho">
          <i class="material-icons modal-title-icon" aria-hidden="true">memory</i>
          AI エンジン設定
        </span>
        <button type="button" class="close-btn" onclick={onClose} aria-label="閉じる">
          <i class="material-icons" aria-hidden="true">close</i>
        </button>
      </div>
      <p class="modal-subtitle">
        複数のエンジン接続先を保存し、棋譜分析時に自由に選択できます。ブラウザから直接接続し、分析結果のみバックエンドで SGF にマージ保存されます。
      </p>
    </div>

    {#if error}
      <div class="feedback-panel error-panel" role="alert">
        <i class="material-icons" aria-hidden="true">error_outline</i>
        <span>{error}</span>
      </div>
    {/if}
    {#if notice}
      <div class="feedback-panel notice-panel" aria-live="polite">
        <i class="material-icons" aria-hidden="true">check_circle_outline</i>
        <span>{notice}</span>
      </div>
    {/if}

    {#if mode === 'list'}
      <div class="list-toolbar">
        <span class="profile-count">{profiles.length} / 20 件登録済み</span>
        <button type="button" class="save-btn" onclick={startCreate} disabled={profiles.length >= 20}>
          <i class="material-icons" style="font-size: 1rem;">add</i>
          新規エンジン追加
        </button>
      </div>

      {#if loading}
        <div class="empty-box">読み込み中...</div>
      {:else if profiles.length === 0}
        <div class="empty-box">
          <i class="material-icons" style="font-size: 2rem; opacity: 0.45;">hub</i>
          <p>まだエンジンが登録されていません。</p>
          <p class="empty-sub">ローカルやリモートで動かしている KataGo / GTP エンドポイントを追加してください。</p>
        </div>
      {:else}
        <div class="profile-list">
          {#each profiles as p (p.id)}
            <div class="profile-card" class:is-default={p.is_default}>
              <div class="profile-main">
                <div class="profile-title-row">
                  <span class="profile-name">{p.name}</span>
                  {#if p.is_default}
                    <span class="badge default-badge">★ デフォルト</span>
                  {/if}
                  <span class="badge type-badge">{getTypeLabel(p.engine_type)}</span>
                </div>
                <div class="profile-url">{p.endpoint_url}</div>
                <div class="profile-meta">
                  <span>{p.default_visits} visits</span>
                  <span>候補 {p.max_candidates} 手</span>
                  {#if p.has_auth_token}
                    <span>認証トークン設定済</span>
                  {/if}
                </div>
              </div>
              <div class="profile-actions">
                {#if !p.is_default}
                  <button type="button" class="icon-action" onclick={() => handleSetDefault(p)} title="デフォルトに設定" aria-label="デフォルトに設定">
                    <i class="material-icons">star_border</i>
                  </button>
                {/if}
                <button type="button" class="icon-action" onclick={() => startEdit(p)} title="編集" aria-label="編集">
                  <i class="material-icons">edit</i>
                </button>
                <button type="button" class="icon-action" onclick={() => startDuplicate(p)} title="複製" aria-label="複製" disabled={profiles.length >= 20}>
                  <i class="material-icons">content_copy</i>
                </button>
                <button type="button" class="icon-action danger" onclick={() => handleDelete(p)} title="削除" aria-label="削除">
                  <i class="material-icons">delete</i>
                </button>
              </div>
            </div>
          {/each}
        </div>
      {/if}

      <div class="modal-footer">
        <button type="button" class="cancel-btn" onclick={onClose}>閉じる</button>
      </div>
    {:else}
      <form onsubmit={handleSave} class="engine-form">
        <div class="form-grid">
          <div class="field-group">
            <label for="eng-name">プロファイル名 *</label>
            <input id="eng-name" type="text" bind:value={name} required placeholder="例: 自宅PC KataGo (高速)" />
          </div>

          <div class="field-group">
            <label for="eng-type">接続方式 *</label>
            <select
              id="eng-type"
              bind:value={engineType}
              onchange={() => {
                if (!editingId && !perspectiveTouched) {
                  reportWinratesAs = getDefaultPerspective(engineType);
                }
              }}
            >
              <option value="katago_ws">KataGo Analysis (WebSocket)</option>
              <option value="gtp_ws">汎用 GTP (WebSocket)</option>
              <option value="katago_http">KataGo Analysis (HTTP REST)</option>
              <option value="katagui_http">KataGUI / select-move (HTTP)</option>
            </select>
          </div>
        </div>

        <div class="field-group">
          <label for="eng-url">接続先 URL *</label>
          <input id="eng-url" type="text" bind:value={endpointUrl} required placeholder={ENGINE_META[engineType].placeholder} />
          <p class="field-hint">{ENGINE_META[engineType].hint}</p>
        </div>

        <div class="form-grid">
          <div class="field-group">
            <label for="eng-visits">デフォルト探索数 (visits)</label>
            <input id="eng-visits" type="number" min="1" max="100000" bind:value={defaultVisits} />
          </div>
          <div class="field-group">
            <label for="eng-cands">候補手表示上限</label>
            <input id="eng-cands" type="number" min="1" max="10" bind:value={maxCandidates} />
          </div>
        </div>

        <div class="field-group">
          <label for="eng-token">
            認証トークン (任意)
            {#if hasStoredToken && !clearToken}
              <span class="token-saved-tag">設定済み・空欄で維持</span>
            {/if}
          </label>
          <div class="token-row">
            <input
              id="eng-token"
              type="password"
              bind:value={authToken}
              disabled={clearToken}
              placeholder={hasStoredToken ? '変更する場合のみ入力' : 'Bearer トークン / WS クエリトークン'}
            />
            {#if hasStoredToken}
              <label class="checkbox-inline">
                <input type="checkbox" bind:checked={clearToken} />
                <span>削除</span>
              </label>
            {/if}
          </div>
        </div>

        <button type="button" class="advanced-toggle" onclick={() => showAdvanced = !showAdvanced}>
          <i class="material-icons" style="font-size: 1rem;">{showAdvanced ? 'expand_less' : 'expand_more'}</i>
          詳細オプション（ルール・勝率視点・互換設定）
        </button>

        {#if showAdvanced}
          <div class="advanced-box">
            <div class="form-grid">
              <div class="field-group">
                <label for="eng-rules">ルール</label>
                <select id="eng-rules" bind:value={rules}>
                  <option value="japanese">japanese (日本ルール)</option>
                  <option value="chinese">chinese (中国ルール)</option>
                  <option value="korean">korean (韓国ルール)</option>
                  <option value="tromp-taylor">tromp-taylor</option>
                </select>
              </div>
              <div class="field-group">
                <label for="eng-perspective">エンジン返却の勝率視点</label>
                <select id="eng-perspective" bind:value={reportWinratesAs} onchange={() => { perspectiveTouched = true; }}>
                  <option value="BLACK">黒視点 (KataGo Analysis 標準)</option>
                  <option value="SIDETOMOVE">手番視点 (GTP / Leela Zero 標準)</option>
                  <option value="WHITE">白視点 (WHITE 固定設定時)</option>
                </select>
              </div>
            </div>

            {#if engineType === 'gtp_ws'}
              <div class="form-grid">
                <div class="field-group">
                  <label for="eng-gtp-sec">1局面あたりの探索秒数</label>
                  <input id="eng-gtp-sec" type="number" min="0.5" max="60" step="0.5" bind:value={gtpTimeSec} />
                </div>
                <div class="field-group">
                  <label for="eng-gtp-cmd">GTP 分析コマンド</label>
                  <select id="eng-gtp-cmd" bind:value={gtpCommand}>
                    <option value="auto">自動判別 (list_commands)</option>
                    <option value="kata-analyze">kata-analyze</option>
                    <option value="lz-analyze">lz-analyze</option>
                  </select>
                </div>
              </div>
            {/if}

            {#if engineType === 'katago_http'}
              <div class="field-group">
                <label for="eng-http-fmt">moves 配列形式</label>
                <select id="eng-http-fmt" bind:value={httpMovesFormat}>
                  <option value="pairs">[["B","Q16"], ...] (KataGo 公式 JSON 互換)</option>
                  <option value="flat">["Q16", ...] (goban-app/katago-server 互換)</option>
                </select>
              </div>
            {/if}

            {#if engineType === 'katago_ws' || engineType === 'gtp_ws'}
              <div class="field-group">
                <label for="eng-ws-param">WS 認証クエリパラメータ名</label>
                <input id="eng-ws-param" type="text" bind:value={wsTokenQueryParam} placeholder="token" />
              </div>
            {/if}
          </div>
        {/if}

        <label class="checkbox-inline" style="margin-top: 8px;">
          <input type="checkbox" bind:checked={isDefault} />
          <span>デフォルトエンジンとして使用する</span>
        </label>

        <div class="test-bar">
          <button type="button" class="test-btn" onclick={handleTestConnection} disabled={testing || !endpointUrl.trim()}>
            <i class="material-icons" style="font-size: 1rem;">wifi_tethering</i>
            {testing ? '接続テスト中...' : '接続テスト'}
          </button>
          {#if testResult}
            <span class="test-result" class:ok={testResult.ok} class:fail={!testResult.ok}>
              {#if testResult.ok}
                ✓ {testResult.engineInfo} ({testResult.latencyMs}ms)
                {#if testResult.capabilities && testResult.capabilities.length > 0}
                  / [{testResult.capabilities.join(', ')}]
                {/if}
              {:else}
                ✕ {testResult.error}
              {/if}
            </span>
          {/if}
        </div>

        <div class="modal-footer">
          <button type="button" class="cancel-btn" onclick={() => { mode = 'list'; error = null; }} disabled={saving}>一覧に戻る</button>
          <button type="submit" class="save-btn" disabled={saving || !name.trim() || !endpointUrl.trim()}>
            {saving ? '保存中...' : editingId ? '変更を保存' : 'エンジンを追加'}
          </button>
        </div>
      </form>
    {/if}
  </div>
</div>

<style>
  .modal-backdrop {
    position: fixed;
    inset: 0;
    background: rgba(20, 24, 22, 0.55);
    backdrop-filter: blur(4px);
    display: flex;
    align-items: center;
    justify-content: center;
    z-index: 2000;
    padding: 16px;
  }

  .modal-content {
    width: 100%;
    max-width: 680px;
    max-height: 90vh;
    overflow-y: auto;
    background: var(--wc-surface);
    color: var(--wc-text);
    border: 2px solid var(--wc-border-solid, var(--wc-text));
    box-shadow: 6px 6px 0px var(--wc-shadow-solid, var(--wc-text));
    padding: 24px;
    box-sizing: border-box;
  }

  .modal-header {
    margin-bottom: 16px;
    border-bottom: 1.5px solid var(--wc-border);
    padding-bottom: 12px;
  }

  .modal-header-row {
    display: flex;
    align-items: center;
    justify-content: space-between;
  }

  .modal-title {
    display: inline-flex;
    align-items: center;
    gap: 8px;
    font-size: 1.25rem;
    font-weight: 700;
  }

  .modal-title-icon {
    color: var(--wc-accent);
  }

  .modal-subtitle {
    margin: 8px 0 0 0;
    font-size: 0.82rem;
    color: var(--wc-text-muted);
    line-height: 1.5;
  }

  .close-btn {
    background: transparent;
    border: 1.5px solid var(--wc-border-solid, var(--wc-text));
    color: var(--wc-text);
    width: 32px;
    height: 32px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    cursor: pointer;
  }

  .feedback-panel {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 10px 12px;
    font-size: 0.82rem;
    margin-bottom: 12px;
    border: 1.5px solid var(--wc-border-solid, var(--wc-text));
  }

  .error-panel {
    background: rgba(229, 57, 53, 0.12);
    color: #c62828;
  }

  .notice-panel {
    background: rgba(46, 125, 50, 0.12);
    color: #2e7d32;
  }

  .list-toolbar {
    display: flex;
    align-items: center;
    justify-content: space-between;
    margin-bottom: 12px;
    gap: 8px;
  }

  .profile-count {
    font-family: 'JetBrains Mono', monospace;
    font-size: 0.78rem;
    color: var(--wc-text-muted);
  }

  .empty-box {
    border: 1.5px dashed var(--wc-border);
    padding: 28px 16px;
    text-align: center;
    color: var(--wc-text-muted);
    font-size: 0.86rem;
  }

  .empty-sub {
    font-size: 0.76rem;
    margin-top: 4px;
  }

  .profile-list {
    display: flex;
    flex-direction: column;
    gap: 10px;
  }

  .profile-card {
    display: flex;
    align-items: flex-start;
    justify-content: space-between;
    gap: 12px;
    padding: 12px 14px;
    border: 1.5px solid var(--wc-border-solid, var(--wc-text));
    background: var(--wc-surface-alt);
    box-shadow: 2px 2px 0px var(--wc-shadow-solid, var(--wc-text));
  }

  .profile-card.is-default {
    border-color: var(--wc-accent);
  }

  .profile-main {
    min-width: 0;
    flex: 1;
  }

  .profile-title-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 6px;
    margin-bottom: 4px;
  }

  .profile-name {
    font-weight: 700;
    font-size: 0.94rem;
  }

  .badge {
    font-size: 0.68rem;
    padding: 1px 6px;
    border: 1px solid var(--wc-border-solid, var(--wc-text));
    font-family: 'JetBrains Mono', monospace;
  }

  .default-badge {
    background: var(--wc-accent);
    color: #fff;
  }

  .type-badge {
    background: var(--wc-surface);
    color: var(--wc-text);
  }

  .profile-url {
    font-family: 'JetBrains Mono', monospace;
    font-size: 0.76rem;
    color: var(--wc-text-muted);
    word-break: break-all;
  }

  .profile-meta {
    display: flex;
    flex-wrap: wrap;
    gap: 10px;
    margin-top: 6px;
    font-size: 0.72rem;
    color: var(--wc-text-muted);
    font-family: 'JetBrains Mono', monospace;
  }

  .profile-actions {
    display: flex;
    gap: 4px;
    flex-shrink: 0;
  }

  .icon-action {
    width: 30px;
    height: 30px;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    border: 1px solid var(--wc-border-solid, var(--wc-text));
    background: var(--wc-surface);
    color: var(--wc-text);
    cursor: pointer;
  }

  .icon-action .material-icons {
    font-size: 1rem;
  }

  .icon-action.danger {
    color: #e53935;
  }

  .engine-form {
    display: flex;
    flex-direction: column;
    gap: 12px;
  }

  .form-grid {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 12px;
  }

  @media (max-width: 600px) {
    .form-grid {
      grid-template-columns: 1fr;
    }
    .profile-card {
      flex-direction: column;
    }
  }

  .field-group {
    display: flex;
    flex-direction: column;
    gap: 4px;
  }

  .field-group label {
    font-size: 0.78rem;
    font-weight: 700;
    color: var(--wc-text);
  }

  .field-group input,
  .field-group select {
    display: block;
    width: 100%;
    height: 38px;
    padding: 0 10px;
    box-sizing: border-box;
    border: 1.5px solid var(--wc-border-solid, var(--wc-text));
    background: var(--wc-surface-alt);
    color: var(--wc-text);
    font-size: 0.85rem;
    border-radius: 0;
    margin: 0;
  }

  .field-hint {
    margin: 2px 0 0 0;
    font-size: 0.72rem;
    color: var(--wc-text-muted);
    line-height: 1.4;
  }

  .token-saved-tag {
    margin-left: 6px;
    font-size: 0.68rem;
    color: #2e7d32;
    font-weight: 600;
  }

  .token-row {
    display: flex;
    align-items: center;
    gap: 10px;
  }

  .checkbox-inline {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    font-size: 0.8rem;
    cursor: pointer;
    flex-shrink: 0;
  }

  .checkbox-inline input[type="checkbox"] {
    position: static;
    opacity: 1;
    pointer-events: auto;
    width: 16px;
    height: 16px;
  }

  .advanced-toggle {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    align-self: flex-start;
    background: transparent;
    border: none;
    color: var(--wc-accent);
    font-size: 0.8rem;
    font-weight: 700;
    cursor: pointer;
    padding: 2px 0;
  }

  .advanced-box {
    border: 1.5px dashed var(--wc-border);
    padding: 12px;
    display: flex;
    flex-direction: column;
    gap: 10px;
    background: var(--wc-surface-alt);
  }

  .test-bar {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 10px;
    margin-top: 4px;
  }

  .test-btn {
    display: inline-flex;
    align-items: center;
    gap: 6px;
    padding: 6px 12px;
    border: 1.5px solid var(--wc-border-solid, var(--wc-text));
    background: var(--wc-surface);
    color: var(--wc-text);
    font-size: 0.8rem;
    font-weight: 700;
    cursor: pointer;
    box-shadow: 2px 2px 0px var(--wc-shadow-solid, var(--wc-text));
  }

  .test-result {
    font-size: 0.78rem;
    font-family: 'JetBrains Mono', monospace;
  }

  .test-result.ok {
    color: #2e7d32;
  }

  .test-result.fail {
    color: #c62828;
  }

  .modal-footer {
    margin-top: 18px;
    padding-top: 14px;
    border-top: 1.5px solid var(--wc-border);
    display: flex;
    justify-content: flex-end;
    gap: 10px;
  }

  .save-btn {
    display: inline-flex;
    align-items: center;
    gap: 4px;
    padding: 8px 16px;
    border: 1.5px solid var(--wc-border-solid, var(--wc-text));
    background: var(--wc-text);
    color: var(--wc-surface);
    font-weight: 700;
    font-size: 0.82rem;
    cursor: pointer;
    box-shadow: 2px 2px 0px var(--wc-shadow-solid, var(--wc-text));
  }

  .cancel-btn {
    padding: 8px 16px;
    border: 1.5px solid var(--wc-border-solid, var(--wc-text));
    background: var(--wc-surface);
    color: var(--wc-text);
    font-weight: 700;
    font-size: 0.82rem;
    cursor: pointer;
  }

  button:disabled {
    opacity: 0.5;
    cursor: not-allowed;
  }
</style>
