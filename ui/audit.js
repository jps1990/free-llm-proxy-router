(() => {
  const routerToggle = $('#audit-router-toggle');
  const portInput = $('#audit-port');
  const ollamaInput = $('#audit-ollama-url');
  const engineSelect = $('#audit-engine');
  const routerStatus = $('#audit-router-status');
  const ramBadge = $('#audit-ram-badge');
  const repoSelect = $('#audit-repo-select');
  const repoRefresh = $('#audit-repo-refresh');
  const repoPath = $('#audit-repo-path');
  const localUrlInput = $('#audit-local-url');
  const passiveToggle = $('#audit-passive-checks');
  const skipHeavyToggle = $('#audit-skip-heavy');
  const skillList = $('#audit-skill-list');
  const modelDatalist = $('#audit-model-options');
  const scanToggle = $('#audit-scan-toggle');
  const openReportBtn = $('#audit-open-report');
  const scanFeedback = $('#audit-scan-status');
  const scanLogs = $('#audit-scan-logs');

  let routerState = {
    running: false,
    ollama_reachable: false,
    available_ram_bytes: 0,
    installed_models: [],
    skills: [],
  };
  let scanState = {
    running: false,
    current_role: '',
    batch: 0,
    total_batches: 0,
    completed_roles: [],
    skipped_roles: [],
    report_path: '',
    error: '',
    logs: [],
  };
  let routerBusy = false;
  let scanBusy = false;
  let pollTimer;
  let ramAutoSet = false;
  const selectedRoles = new Set(['triage', 'sast', 'crypto', 'redteam', 'deep', 'report']);
  const overrides = {};

  function formatGiB(bytes) {
    if (!bytes || bytes <= 0) return '';
    return `${(bytes / (1024 ** 3)).toFixed(1)} GiB`;
  }

  function renderModelDatalist() {
    const models = new Set([
      ...(routerState.installed_models || []).map((m) => `ollama-local/${m}`),
      'auto', 'coding', 'performance', 'balanced', 'reliable', 'speed',
    ]);
    modelDatalist.replaceChildren(...Array.from(models).map((m) => {
      const opt = document.createElement('option');
      opt.value = m;
      return opt;
    }));
  }

  function roleBadge(skill) {
    if (scanState.running && scanState.current_role === skill.id) {
      if (scanState.total_batches > 1) {
        return { cls: 'running', text: t('audit.stage.batch', { batch: scanState.batch, total: scanState.total_batches }) };
      }
      return { cls: 'running', text: t('audit.stage.running') };
    }
    if ((scanState.completed_roles || []).includes(skill.id)) {
      return { cls: 'done', text: t('audit.stage.done') };
    }
    if ((scanState.skipped_roles || []).includes(skill.id)) {
      return { cls: 'muted', text: t('audit.stage.skipped') };
    }
    return { cls: 'muted', text: t('audit.stage.waiting') };
  }

  function renderSkills() {
    renderModelDatalist();
    const useCloud = engineSelect.value === 'cloud';
    skillList.replaceChildren(...(routerState.skills || []).map((skill) => {
      const li = document.createElement('li');
      li.className = 'audit-skill-row';

      const cb = document.createElement('input');
      cb.type = 'checkbox';
      cb.checked = selectedRoles.has(skill.id) && !(skill.heavy && skipHeavyToggle.checked);
      cb.disabled = scanState.running || (skill.heavy && skipHeavyToggle.checked);
      cb.addEventListener('change', () => {
        if (cb.checked) selectedRoles.add(skill.id);
        else selectedRoles.delete(skill.id);
      });

      const meta = document.createElement('div');
      meta.className = 'audit-skill-meta';
      const title = document.createElement('strong');
      title.textContent = `${skill.order}. ${skill.agent} — ${skill.title}`;
      const sub = document.createElement('span');
      sub.className = 'audit-skill-model';
      sub.textContent = skill.model + (skill.heavy ? ` · ${t('audit.heavyTag')}` : '');
      meta.append(title, sub);

      const overrideInput = document.createElement('input');
      overrideInput.type = 'text';
      overrideInput.className = 'audit-model-override';
      overrideInput.setAttribute('list', 'audit-model-options');
      overrideInput.placeholder = t('audit.overridePlaceholder');
      overrideInput.value = overrides[skill.id] || '';
      overrideInput.disabled = scanState.running;
      overrideInput.addEventListener('input', () => {
        overrides[skill.id] = overrideInput.value.trim();
      });

      const badges = document.createElement('div');
      badges.className = 'audit-badges';
      if (!useCloud) {
        const inst = document.createElement('span');
        inst.className = `audit-badge ${skill.installed ? 'done' : 'warn'}`;
        inst.textContent = t(skill.installed ? 'audit.model.ready' : 'audit.model.missing');
        badges.append(inst);
      }
      const st = roleBadge(skill);
      const stageBadge = document.createElement('span');
      stageBadge.className = `audit-badge ${st.cls}`;
      stageBadge.textContent = st.text;
      badges.append(stageBadge);

      li.append(cb, meta, overrideInput, badges);
      return li;
    }));
  }

  function render() {
    routerToggle.disabled = routerBusy || !hasTauri;
    routerToggle.textContent = t(routerBusy ? 'production.loading' : routerState.running ? 'audit.stop' : 'audit.start');
    portInput.disabled = routerBusy || routerState.running;

    const routerMsg = t(routerState.running ? 'audit.router.running' : 'audit.router.stopped', { port: portInput.value || '8090' });
    const ollamaMsg = t(routerState.ollama_reachable ? 'audit.ollama.ok' : 'audit.ollama.down');
    routerStatus.textContent = `${routerMsg} · ${ollamaMsg}`;

    const ramText = formatGiB(routerState.available_ram_bytes);
    ramBadge.hidden = !ramText;
    ramBadge.textContent = ramText ? t('audit.ram', { ram: ramText }) : '';

    scanToggle.disabled = scanBusy || !hasTauri;
    scanToggle.textContent = t(scanBusy ? 'production.loading' : scanState.running ? 'audit.scan.stop' : 'audit.scan.start');
    openReportBtn.hidden = !scanState.report_path;

    if (scanState.error) {
      scanFeedback.textContent = scanState.error;
    } else if (scanState.running) {
      scanFeedback.textContent = t('audit.scan.running', { role: scanState.current_role || 'preflight' });
    } else if (scanState.report_path) {
      scanFeedback.textContent = t('audit.scan.done', { path: scanState.report_path });
    } else {
      scanFeedback.textContent = '';
    }

    const logLines = scanState.logs || [];
    scanLogs.hidden = logLines.length === 0;
    scanLogs.textContent = logLines.join('\n');
    scanLogs.scrollTop = scanLogs.scrollHeight;

    renderSkills();
  }

  async function refreshRouter(action = 'status') {
    if (!hasTauri) return;
    routerBusy = action !== 'status';
    render();
    try {
      const raw = await invoke('audit_router', {
        action,
        port: Number(portInput.value || 8090),
        ollamaUrl: ollamaInput.value.trim(),
      });
      routerState = JSON.parse(raw);
      if (!ramAutoSet && routerState.available_ram_bytes > 0) {
        ramAutoSet = true;
        if (routerState.available_ram_bytes < 10 * (1024 ** 3)) {
          skipHeavyToggle.checked = true;
        }
      }
    } catch (err) {
      routerStatus.textContent = errorText(err, 'toast.statusFail');
    } finally {
      routerBusy = false;
      render();
    }
  }

  async function refreshRepos() {
    if (!hasTauri) return;
    try {
      const repos = await invoke('audit_list_repos', {});
      const saved = localStorage.getItem('audit-repo-path') || '';
      const placeholder = document.createElement('option');
      placeholder.value = '';
      placeholder.textContent = repos.length ? t('audit.repo.choose') : t('audit.repo.none');
      repoSelect.replaceChildren(placeholder, ...repos.map((r) => {
        const opt = document.createElement('option');
        opt.value = r.path;
        opt.textContent = `${r.name} [${r.kind}] — ${r.path}`;
        return opt;
      }));
      if (saved && !repoPath.value) {
        repoPath.value = saved;
      } else if (!repoPath.value && repos.length) {
        repoPath.value = repos[0].path;
        repoSelect.value = repos[0].path;
      }
    } catch (err) {
      scanFeedback.textContent = errorText(err, 'toast.statusFail');
    }
  }

  async function pollScan() {
    clearTimeout(pollTimer);
    if (!hasTauri) return;
    try {
      scanState = await invoke('audit_scan', { action: 'status' });
      render();
      if (scanState.running) {
        pollTimer = setTimeout(pollScan, 1500);
      }
    } catch (err) {
      scanFeedback.textContent = errorText(err, 'toast.statusFail');
    }
  }

  routerToggle.addEventListener('click', () => refreshRouter(routerState.running ? 'stop' : 'start'));
  repoRefresh.addEventListener('click', () => { refreshRepos(); refreshRouter('status'); });
  repoSelect.addEventListener('change', () => {
    if (repoSelect.value) {
      repoPath.value = repoSelect.value;
      localStorage.setItem('audit-repo-path', repoPath.value);
    }
  });
  repoPath.addEventListener('change', () => localStorage.setItem('audit-repo-path', repoPath.value.trim()));
  skipHeavyToggle.addEventListener('change', renderSkills);
  engineSelect.addEventListener('change', renderSkills);

  scanToggle.addEventListener('click', async () => {
    if (!hasTauri || scanBusy) return;
    scanBusy = true;
    render();
    try {
      if (scanState.running) {
        scanState = await invoke('audit_scan', { action: 'stop' });
      } else {
        const useCloud = engineSelect.value === 'cloud';
        const mainPort = Number($('#port-input')?.value || 8080);
        const auditPort = Number(portInput.value || 8090);
        const proxyUrl = useCloud ? `http://127.0.0.1:${mainPort}` : `http://127.0.0.1:${auditPort}`;

        const effectiveOverrides = {};
        const cloudDefaults = { triage: 'auto', sast: 'coding', crypto: 'coding', redteam: 'performance', deep: 'performance', report: 'balanced' };
        for (const skill of routerState.skills || []) {
          if (overrides[skill.id]) {
            effectiveOverrides[skill.id] = overrides[skill.id];
          } else if (useCloud) {
            effectiveOverrides[skill.id] = cloudDefaults[skill.id] || 'auto';
          }
        }

        const roles = (routerState.skills || [])
          .filter((s) => selectedRoles.has(s.id) && !(s.heavy && skipHeavyToggle.checked))
          .map((s) => s.id);
        if (roles.length === 0) {
          scanState.error = t('audit.noRoles');
          return;
        }

        scanState = await invoke('audit_scan', {
          action: 'start',
          root: repoPath.value.trim(),
          proxyUrl,
          ollamaUrl: ollamaInput.value.trim(),
          skipOllama: useCloud,
          localUrl: localUrlInput.value.trim(),
          roles,
          modelOverrides: effectiveOverrides,
          passiveChecks: passiveToggle.checked,
          skipHeavy: skipHeavyToggle.checked,
          maxFiles: 35,
        });
        pollTimer = setTimeout(pollScan, 1000);
      }
    } catch (err) {
      scanState.error = errorText(err, 'toast.startFail');
    } finally {
      scanBusy = false;
      render();
    }
  });

  openReportBtn.addEventListener('click', async () => {
    if (!scanState.report_path) return;
    try {
      await invoke('open_local_path', { path: scanState.report_path });
    } catch (err) {
      showToast(errorText(err, 'toast.linkFail'));
    }
  });

  document.addEventListener('language-changed', render);
  render();
  if (hasTauri) {
    refreshRouter('status');
    refreshRepos();
    pollScan();
  }
})();
