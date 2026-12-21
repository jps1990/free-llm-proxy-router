(() => {
  const button = $('#cursor-tunnel-toggle');
  const feedback = $('#cursor-tunnel-status');
  let state = 'stopped';
  let busy = false;
  let timer;
  let error = '';

  function render() {
    button.disabled = busy || !hasTauri;
    button.textContent = t(busy ? 'production.loading' : state === 'running' ? 'tunnel.stop' : 'tunnel.start');
    feedback.textContent = error ? errorText(error, 'toast.statusFail')
      : t(state === 'stopped' ? 'production.stopped' : `tunnel.${state}`);
  }

  async function refresh(action) {
    clearTimeout(timer);
    try {
      state = await invoke('cursor_tunnel', { action });
      error = '';
      if (action !== 'status' || state === 'running') document.dispatchEvent(new Event('cursor-tunnel-updated'));
      if (state === 'running') timer = setTimeout(() => refresh('status'), 2000);
    } catch (failure) {
      error = failure;
    }
    render();
  }

  button.addEventListener('click', async () => {
    busy = true;
    render();
    await refresh(state === 'running' ? 'stop' : 'start');
    busy = false;
    render();
  });
  $('#cursor-tunnel-keys').addEventListener('click', () => {
    const target = $('#production-key-target');
    if (target.value !== 'tunnel') {
      target.value = 'tunnel';
      target.dispatchEvent(new Event('change'));
    }
  });
  document.addEventListener('language-changed', render);
  render();
  if (hasTauri) refresh('status');
})();
