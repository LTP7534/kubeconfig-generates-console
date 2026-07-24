(function () {
  // ---------- 私钥上传 ----------
  document.getElementById('keyUpload').addEventListener('change', function () {
    var file = this.files[0];
    if (!file) return;
    var fd = new FormData();
    fd.append('file', file);

    var msg = document.getElementById('keyUploadMsg');
    msg.className = 'result-msg';
    msg.textContent = '上传中...';

    fetch('/api/privatekeys/upload', { method: 'POST', body: fd })
      .then(function (r) { return r.json(); })
      .then(function (data) {
        if (data.ok) {
          msg.className = 'result-msg ok';
          msg.textContent = '已上传: ' + data.name;
          _kcfg.loadPrivateKeys();
          setTimeout(function () { document.getElementById('privatekeySelect').value = data.name; }, 300);
        } else {
          msg.className = 'result-msg error';
          msg.textContent = '上传失败: ' + (data.error || '');
        }
      })
      .catch(function () {
        msg.className = 'result-msg error';
        msg.textContent = '上传请求失败';
      });
    this.value = '';
  });

  function defaultSaName() {
    var chars = 'abcdefghijklmnopqrstuvwxyz0123456789';
    var s = 'sa';
    for (var i = 0; i < 8; i++) { s += chars[Math.floor(Math.random() * chars.length)]; }
    return s;
  }

  // ---------- 表单提交 ----------
  document.getElementById('genForm').addEventListener('submit', function (e) {
    e.preventDefault();

    var scriptSel = document.getElementById('script');
    if (!scriptSel.value) {
      var sh = document.getElementById('scriptHint');
      sh.classList.remove('hidden');
      var rm = document.getElementById('resultMsg');
      rm.className = 'result-msg error';
      rm.textContent = '请选择一个脚本';
      scriptSel.focus();
      return;
    }
    document.getElementById('scriptHint').classList.add('hidden');

    var rm = document.getElementById('resultMsg');
    rm.className = 'result-msg';
    rm.textContent = '生成中...';

    var fd = new FormData(document.getElementById('genForm'));

    if (document.getElementById('level').value !== 'namespace') {
      fd.delete('namespace');
    }

    if (document.getElementById('type').value !== 'cert') {
      fd.delete('sshMethod');
      fd.delete('sshUser');
      fd.delete('sshPass');
      fd.delete('privatekey');
    }

    function cleanRoleField(fdKey, textareaId) {
      var ta = document.getElementById(textareaId);
      if (ta.classList.contains('hidden') || !ta.value.trim()) {
        fd.delete(fdKey);
      }
    }
    cleanRoleField('customClusterRole', 'customClusterRole');
    cleanRoleField('customNamespacedRole', 'customNamespacedRole');

    var saWrap = document.getElementById('saWrap');
    var saInput = document.getElementById('serviceAccount');
    if (saWrap.classList.contains('hidden')) {
      fd.delete('serviceAccount');
    } else {
      if (!saInput.value.trim()) {
        saInput.value = defaultSaName();
      }
      fd.set('serviceAccount', saInput.value.trim());
    }

    fetch('/generate/create', { method: 'POST', body: fd })
      .then(function (r) { return r.json(); })
      .then(function (data) {
        if (data.ok) {
          rm.className = 'result-msg ok';
          rm.textContent = '创建成功，ID: ' + data.id +
            '，结束时间: ' + (data.end || '∞');
          document.getElementById('genForm').reset();
          _kcfg.syncNamespace();
          _kcfg.syncCertSection();
          document.getElementById('customClusterRole').classList.add('hidden');
          document.getElementById('customNamespacedRole').classList.add('hidden');
          saWrap.classList.add('hidden');
          saInput.value = '';
          document.getElementById('saHint').textContent = '';
          document.getElementById('keyUploadMsg').textContent = '';
        } else {
          rm.className = 'result-msg error';
          rm.textContent = '失败: ' + (data.error || '未知错误');
        }
      })
      .catch(function (err) {
        rm.className = 'result-msg error';
        rm.textContent = '请求失败: ' + err;
      });
  });

  // 页面加载时初始化所有状态
  _kcfg.syncNamespace();
  _kcfg.syncCertSection();
  _kcfg.syncValidity();
})();
