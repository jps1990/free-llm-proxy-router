(() => {
  const toggle = $('#production-toggle');
  const port = $('#production-port');
  const keyInput = $('#production-key');
  const copyKey = $('#production-copy-key');
  const feedback = $('#production-status');
  const remoteFeedback = $('#production-remote-status');
  const contextInput = $('#production-context');
  const publicURL = $('#production-public-url');
  const hostSettings = $('#production-host-settings');
  const keyTarget = $('#production-key-target');
  const keyList = $('#production-key-list');
  const issuedKey = $('#production-issued-key');
  const keyFeedback = $('#production-key-feedback');
  let state = { running: false, has_key: false, port: 0 };
  let keys = [];
  let keyBusy = false;
  let busy = false;
  let statusError = '';
  let verified = false;

  function render() {
    toggle.textContent = t(busy ? 'production.loading' : state.running ? 'production.stop' : 'production.start');
    toggle.disabled = busy || keyBusy || !hasTauri;
    port.disabled = busy || state.running;
    contextInput.disabled = busy || keyBusy;
    publicURL.disabled = busy || state.running;
    feedback.textContent = statusError
      ? errorText(statusError, 'toast.statusFail')
      : t(state.running ? 'production.running' : 'production.stopped');
    const address = $('#production-address');
    address.hidden = !state.running;
    address.textContent = state.running ? `${state.address}/v1` : '';
    keyTarget.disabled = busy || keyBusy;
    const tunnel = keyTarget.value === 'tunnel';
    $('#production-key-actions').hidden = tunnel
      ? !keys.some((key) => key.legacy)
      : !state.has_key || (state.managed_keys && !keys.some((key) => key.legacy));
    copyKey.textContent = t(keyInput.hidden ? 'production.copyKey' : 'production.hideKey');
    $('#production-create-key').hidden = !tunnel && !state.managed_keys;
    $('#production-create-button').disabled = busy || keyBusy || !hasTauri;
    keyList.replaceChildren(...keys.map(({ name }) => {
      const row = document.createElement('li');
      const label = document.createElement('span');
      label.textContent = name;
      row.append(label);
      for (const [action, translation] of [['rotate', 'production.rotateKey'], ['revoke', 'production.revokeKey']]) {
        const button = document.createElement('button');
        button.className = 'copy-button';
        button.type = 'button';
        button.textContent = t(translation);
        button.disabled = busy || keyBusy;
        button.addEventListener('click', () => changeKey(action, name));
        row.append(button);
      }
      return row;
    }));
    if (verified) remoteFeedback.textContent = t('production.verified');
  }

  function syncStatus(output) {
    state = JSON.parse(output);
    if (state.running) {
      port.value = state.port;
      publicURL.value = state.address?.startsWith('https://') ? state.address : '';
    }
  }

  async function refresh() {
    try {
      const dockerContext = contextInput.value.trim();
      const result = await invoke('docker_router', { action: 'status', dockerContext });
      if (contextInput.value.trim() !== dockerContext) return;
      syncStatus(result);
      statusError = '';
      await refreshKeys(dockerContext);
    } catch (error) {
      statusError = error;
    }
    render();
  }

  async function refreshKeys(dockerContext) {
    const target = keyTarget.value;
    const list = target === 'tunnel' || state.managed_keys
      ? JSON.parse(await invoke(keyCommand(), { action: 'key-list', dockerContext }))
      : [];
    if (keyTarget.value === target && contextInput.value.trim() === dockerContext) keys = list;
  }

  function keyCommand() {
    return keyTarget.value === 'tunnel' ? 'cursor_tunnel_keys' : 'docker_router';
  }

  function hideIssuedKey() {
    issuedKey.value = '';
    $('#production-issued-key-panel').hidden = true;
  }

  async function changeKey(action, name) {
    if (keyBusy || busy) return;
    if (action !== 'create' && !window.confirm(t(action === 'rotate' ? 'production.confirmRotate' : 'production.confirmRevoke', { name }))) return;
    keyBusy = true;
    keyFeedback.textContent = '';
    hideIssuedKey();
    keyInput.value = '';
    keyInput.hidden = true;
    render();
    const dockerContext = contextInput.value.trim();
    try {
      const secret = await invoke(keyCommand(), { action: `key-${action}`, keyName: name, dockerContext });
      if (action !== 'revoke') {
        issuedKey.value = secret;
        $('#production-issued-key-panel').hidden = false;
        issuedKey.select();
      } else {
        keyFeedback.textContent = t('production.keyRevoked');
      }
      if (action === 'create') $('#production-key-name').value = '';
      await refreshKeys(dockerContext);
    } catch (error) {
      keyFeedback.textContent = errorText(error, 'toast.statusFail');
    } finally {
      keyBusy = false;
      render();
    }
  }

  $('#production-create-key').addEventListener('submit', (event) => {
    event.preventDefault();
    changeKey('create', $('#production-key-name').value.trim());
  });
  $('#production-hide-issued-key').addEventListener('click', hideIssuedKey);
  $('#production-copy-issued-key').addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(issuedKey.value);
      showToast(t('production.copiedKey'));
    } catch {
      issuedKey.select();
    }
  });

  toggle.addEventListener('click', async () => {
    if (busy || (!state.running && (!port.reportValidity() || !publicURL.reportValidity()))) return;
    busy = true;
    statusError = '';
    const dockerContext = contextInput.value.trim();
    render();
    try {
      if (state.running) {
        await invoke('docker_router', { action: 'stop', dockerContext });
        keyInput.value = '';
        keyInput.hidden = true;
        await refresh();
      } else {
        const output = await invoke('docker_router', {
          action: 'start', port: Number(port.value), strategy: $('#strategy-select').value,
          dockerContext, publicUrl: publicURL.value.trim(),
        });
        syncStatus(output);
        await refreshKeys(dockerContext);
        localStorage.setItem('production-port', port.value);
        localStorage.setItem('production-public-url', publicURL.value);
      }
    } catch (error) {
      statusError = error;
    } finally {
      busy = false;
      render();
    }
  });

  copyKey.addEventListener('click', async () => {
    if (!keyInput.hidden) {
      keyInput.hidden = true;
      keyInput.value = '';
      render();
      return;
    }
    try {
      const key = await invoke(keyCommand(), { action: 'key', dockerContext: contextInput.value.trim() });
      try {
        await navigator.clipboard.writeText(key);
        showToast(t('production.copiedKey'));
      } catch {
        keyInput.value = key;
        keyInput.hidden = false;
        keyInput.select();
        render();
      }
    } catch (error) {
      showToast(errorText(error, 'toast.statusFail'));
    }
  });

  const remoteURL = $('#production-remote-url');
  const remoteKey = $('#production-remote-key');
  const checkButton = $('#production-check-button');
  remoteURL.value = localStorage.getItem('production-remote-url') || 'https://ia.chatprout.com';
  checkButton.disabled = !hasTauri;
  $('#production-check').addEventListener('submit', async (event) => {
    event.preventDefault();
    if (checkButton.disabled) return;
    checkButton.disabled = true;
    verified = false;
    remoteFeedback.textContent = t('production.loading');
    try {
      const address = await invoke('check_production_router', { address: remoteURL.value, key: remoteKey.value });
      localStorage.setItem('production-remote-url', address);
      remoteURL.value = address;
      remoteKey.value = '';
      verified = true;
      remoteFeedback.textContent = t('production.verified');
    } catch (error) {
      remoteFeedback.textContent = errorText(error, 'toast.statusFail');
    } finally {
      checkButton.disabled = false;
    }
  });
  $('#production-check').addEventListener('input', () => {
    verified = false;
    remoteFeedback.textContent = '';
  });

  port.value = localStorage.getItem('production-port') || '8080';
  contextInput.value = localStorage.getItem('production-context') || '';
  publicURL.value = localStorage.getItem('production-public-url') || '';
  hostSettings.open = Boolean(contextInput.value || publicURL.value);
  keyTarget.value = localStorage.getItem('production-key-target') === 'docker' ? 'docker' : 'tunnel';
  async function refreshKeyPanel() {
    if (!hasTauri || busy || keyBusy) return;
    try {
      await refreshKeys(contextInput.value.trim());
    } catch (error) {
      keyFeedback.textContent = errorText(error, 'toast.statusFail');
    }
    render();
  }
  keyTarget.addEventListener('change', () => {
    localStorage.setItem('production-key-target', keyTarget.value);
    keyInput.hidden = true;
    keyInput.value = '';
    hideIssuedKey();
    keyFeedback.textContent = '';
    keys = [];
    render();
    refreshKeyPanel();
  });
  document.addEventListener('cursor-tunnel-updated', () => {
    if (keyTarget.value === 'tunnel') refreshKeyPanel();
  });
  contextInput.addEventListener('change', async () => {
    localStorage.setItem('production-context', contextInput.value.trim());
    localStorage.removeItem('production-public-url');
    keyInput.hidden = true;
    keyInput.value = '';
    hideIssuedKey();
    keyFeedback.textContent = '';
    keys = [];
    publicURL.value = '';
    state = { running: false, has_key: false, port: 0 };
    busy = true;
    render();
    await refresh();
    busy = false;
    render();
  });
  document.addEventListener('language-changed', render);
  document.addEventListener('visibilitychange', () => {
    if (hasTauri && !document.hidden && !busy && !keyBusy) refresh();
  });
  render();
  if (hasTauri) {
    refresh();
    if (keyTarget.value === 'tunnel') refreshKeyPanel();
  }
})();
