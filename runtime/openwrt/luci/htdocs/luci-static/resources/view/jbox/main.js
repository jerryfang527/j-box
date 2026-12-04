'use strict';
'require view';
'require rpc';
'require ui';
'require fs';

// ---------------------------------------------------------------------------
// 自带翻译表
//
// 不用 LuCI 的 _():它查的是已加载的翻译目录,而我们的发布模型只铺文件、不走
// ipk 构建,拿不到 po2lmo 去编译 .po → .lmo。结果是只有恰好存在于 luci-base
// 目录里的串被翻译(Status/Stop/Restart/Emergency),自定义串全是英文,页面
// 中英混杂。这里自己查表,行为确定:简体、繁体各一份,其余语言一律英文。
// ---------------------------------------------------------------------------
var I18N = {
	'zh-Hans': {
		'Full management lives in the Jbox panel:':
			'完整管理请到 Jbox 面板:',
		'Password:': '密码:',
		'View password': '查看密码',
		'Panel password': '面板密码',
		'Reading...': '正在读取…',
		'Panel address: %s': '面板地址:%s',
		'No password yet. Open %s in a browser and set one on first visit.': '还没有设置密码。用浏览器打开 %s,首次打开时设置。',
		'Could not read the password (the panel database is missing, or the Node runtime is unavailable).':
			'读不到密码(面板数据库不在,或 Node 运行时不可用)。',
		'Core': '内核',
		'%s core': '%s 内核',
		'Select core': '选择内核',
		'Core information unavailable': '无法读取内核信息',
		'Version unavailable': '无法读取版本',
		'Switch core': '切换内核',
		'Switch to %s and start it? Network access may briefly be interrupted.': '切换并启动 %s？网络可能短暂中断。',
		'Jbox panel': 'Jbox 面板',
		'Jbox upgrade': 'Jbox 升级',
		'Stopping also turns off autostart (so it stays stopped after a reboot) and restores plain internet access: the IPv6 leak block and the Jbox DNS upstream are removed. The panel stays reachable.':
			'停止会同时关闭开机自启(重启后不会自己跑起来),并恢复正常上网:IPv6 泄漏拦截与 Jbox 写入的 DNS 上游都会被移除。面板仍然可以访问。',
		'Autostart': '开机自启',
		'running': '运行中',
		'stopped': '已停止',
		'on': '开',
		'off': '关',
		'Start': '启动',
		'Stop': '停止',
		'Restart': '重启',
		'Enable autostart': '开启自启',
		'Disable autostart': '关闭自启',
		'Check for updates': '检查更新',
		'Checking...': '检查中…',
		'Up to date.': '已是最新版本。',
		'New version available: %s': '有新版本:%s',
		'Could not check (network unreachable or blocked).': '无法检查(网络不通或被拦截)。',
		'Not installed': '未安装',
		'Action sent: %s %s': '已发送操作:%s %s',
		'Action failed: %s': '操作失败:%s',
		'init action failed': '服务操作未成功',
		'Generating the config and starting the core…': '正在生成配置并启动内核…',
		'Core started.': '内核已启动。',
		'The core did not start: %s': '内核没有起来:%s',
		'The core is still starting. Check it in the Jbox panel (Backend) in a moment.': '内核还在启动,请稍后到 Jbox 面板「后端设置」查看。',
		'Update now': '立即更新',
		'Current version: %s': '当前版本:%s',
		'New version: %s': '新版本:%s',
		'Confirm update': '确认更新',
		'This will stop services and replace program files. The panel will be briefly unavailable. Continue?':
			'此操作会停止服务并替换程序文件,期间面板会短暂不可用。确定继续吗?',
		'Unavailable': '不可用',
		'Updating to %s...': '正在更新到 %s…',
		'Starting update...': '正在启动更新…',
		'Update started. This may take a few minutes (about 80MB to download).':
			'更新已开始,可能需要几分钟(约需下载 80MB)。',
		'Update complete: now on %s.': '更新完成,当前版本:%s。',
		'Already up to date (no changes made).': '已是最新版本(未做任何改动)。',
		'Update timed out. It may still be running in the background; check again shortly.':
			'更新超时。它可能仍在后台运行,请稍后再检查一次。',
		'Update failed.': '更新失败。',
		'Update failed': '更新失败',
		'Update failed: %s': '更新失败:%s',
		'Update failed to start': '启动更新失败/无响应',
		'Update did not start. No response after 20 seconds — check the log below, or run the update over SSH instead: sh /opt/jbox/update.sh':
			'更新未能启动,20 秒内没有任何响应——请查看下方日志,或改用 SSH 手动执行:sh /opt/jbox/update.sh',
		'Update progress unavailable': '无法读取更新进度',
		'Cannot read update progress for this session. The update may still be running in the background — this usually means the LuCI session needs to log in again for newly granted permissions to take effect. You can also check directly over SSH: cat /tmp/jbox-update.status':
			'本次会话无法读取更新进度。更新可能仍在后台运行——这通常是因为需要重新登录 LuCI 让新授予的权限生效。也可以改用 SSH 直接查看:cat /tmp/jbox-update.status',
		'Recent update log:': '最近的更新日志:',
		'Update script not found. Run it manually over SSH.': '未找到升级脚本,请通过 SSH 手动执行。',
		'Preparing...': '正在准备…',
		'Selecting fastest download source...': '正在自动选择最快下载源…',
		'Downloading...': '正在下载…',
		'Source: %s': '下载源:%s',
		'Source attempts: %s': '切源记录:%s',
		'Verifying checksum...': '正在校验…',
		'Extracting...': '正在解包…',
		'Replacing program files (cannot cancel)...': '正在替换程序文件(无法取消)…',
		'Finishing...': '正在收尾…',
		'Update cancelled.': '更新已取消。',
		'Cancel update': '取消更新',
		'Cancelling...': '正在取消…',
		'Cancellation requested. The update will stop shortly.': '已请求取消,更新将很快停止。',
		'Already in the replacement stage; cannot cancel now.': '已进入替换阶段,无法取消。',
		'No update is currently running.': '当前没有正在运行的更新。',
		'Cancel request failed: %s': '取消请求失败:%s',
		'Past this point, cancelling is no longer possible.': '进入此阶段后将无法取消。',
		'Close': '关闭',
		'Remove Jbox from this router. Services are stopped, DNS and firewall changes are reverted, and the LuCI page disappears after the next refresh.':
			'从这台路由器上移除 Jbox。服务会被停止,DNS 与防火墙改动会被还原,刷新后本页面也会消失。',
		'Change port': '修改端口',
		'Change panel port': '修改面板端口',
		'The panel listens on this port. Changing it restarts the panel if it is running.':
			'面板监听这个端口。修改后如果面板正在运行,会自动重启一次。',
		'Port': '端口',
		'Save': '保存',
		'Enter a port between 1024 and 65535.': '请填 1024-65535 之间的端口。',
		'Checking and saving...': '正在检测端口并保存…',
		'Could not change the port.': '端口没能改成。',
		'Panel port changed to %s and the panel was restarted. New address: %s':
			'面板端口已改为 %s,面板已重启。新地址:%s',
		'Panel port changed to %s. New address: %s': '面板端口已改为 %s。新地址:%s',
		'Uninstall Jbox': '卸载 Jbox',
		'Also delete data (subscriptions, password, rule sets)': '同时删除数据(订阅、密码、规则集)',
		'Keeping data lets a later re-install reuse it. Delete it for a completely fresh start.':
			'保留数据可供以后重新安装时复用;要彻底重来就勾选删除。',
		'This cannot be undone. Continue?': '此操作不可撤销,确定继续吗?',
		'Cancel': '取消',
		'Confirm uninstall': '确认卸载',
		'Uninstalling...': '正在卸载…',
		'Uninstalled. Please refresh the page.': '卸载成功,请刷新网页。',
		'Back to home page': '返回首页',
		'Uninstall failed: %s': '卸载失败:%s',
		'Uninstall failed.': '卸载失败。',
		'Recent uninstall log:': '最近的卸载日志:',
		'Stopping services...': '正在停止服务…',
		'Reverting firewall rules...': '正在还原防火墙规则…',
		'Removing init scripts and LuCI files...': '正在删除启动脚本与 LuCI 文件…',
		'Deleting program files...': '正在删除程序文件…',
		'No result yet. The uninstall may still be running in the background — check over SSH: cat /tmp/jbox-uninstall.status':
			'暂时没有结果。卸载可能仍在后台进行——可用 SSH 查看:cat /tmp/jbox-uninstall.status',
		'Uninstall script not found. Run it manually over SSH.': '未找到卸载脚本,请通过 SSH 手动执行。'
	},
	'zh-Hant': {
		'Full management lives in the Jbox panel:':
			'完整管理請到 Jbox 面板:',
		'Password:': '密碼:',
		'View password': '檢視密碼',
		'Panel password': '面板密碼',
		'Reading...': '正在讀取…',
		'Panel address: %s': '面板位址:%s',
		'No password yet. Open %s in a browser and set one on first visit.': '還沒有設定密碼。用瀏覽器開啟 %s,首次開啟時設定。',
		'Could not read the password (the panel database is missing, or the Node runtime is unavailable).':
			'讀不到密碼(面板資料庫不在,或 Node 執行環境不可用)。',
		'Core': '核心',
		'%s core': '%s 核心',
		'Select core': '選擇核心',
		'Core information unavailable': '無法讀取核心資訊',
		'Version unavailable': '無法讀取版本',
		'Switch core': '切換核心',
		'Switch to %s and start it? Network access may briefly be interrupted.': '切換並啟動 %s？網路可能短暫中斷。',
		'Jbox panel': 'Jbox 面板',
		'Jbox upgrade': 'Jbox 升級',
		'Stopping also turns off autostart (so it stays stopped after a reboot) and restores plain internet access: the IPv6 leak block and the Jbox DNS upstream are removed. The panel stays reachable.':
			'停止會同時關閉開機自啟(重新啟動後不會自己執行),並恢復正常上網:IPv6 洩漏攔截與 Jbox 寫入的 DNS 上游都會被移除。面板仍然可以存取。',
		'Autostart': '開機自啟',
		'running': '執行中',
		'stopped': '已停止',
		'on': '開',
		'off': '關',
		'Start': '啟動',
		'Stop': '停止',
		'Restart': '重新啟動',
		'Enable autostart': '開啟自啟',
		'Disable autostart': '關閉自啟',
		'Check for updates': '檢查更新',
		'Checking...': '檢查中…',
		'Up to date.': '已是最新版本。',
		'New version available: %s': '有新版本:%s',
		'Could not check (network unreachable or blocked).': '無法檢查(網路不通或被攔截)。',
		'Not installed': '未安裝',
		'Action sent: %s %s': '已傳送操作:%s %s',
		'Action failed: %s': '操作失敗:%s',
		'init action failed': '服務操作未成功',
		'Generating the config and starting the core…': '正在產生設定並啟動核心…',
		'Core started.': '核心已啟動。',
		'The core did not start: %s': '核心沒有啟動:%s',
		'The core is still starting. Check it in the Jbox panel (Backend) in a moment.': '核心還在啟動,請稍後到 Jbox 面板「後端設定」查看。',
		'Update now': '立即更新',
		'Current version: %s': '目前版本:%s',
		'New version: %s': '新版本:%s',
		'Confirm update': '確認更新',
		'This will stop services and replace program files. The panel will be briefly unavailable. Continue?':
			'此操作會停止服務並替換程式檔案,期間面板會短暫無法使用。確定要繼續嗎?',
		'Unavailable': '不可用',
		'Updating to %s...': '正在更新到 %s…',
		'Starting update...': '正在啟動更新…',
		'Update started. This may take a few minutes (about 80MB to download).':
			'更新已開始,可能需要幾分鐘(約需下載 80MB)。',
		'Update complete: now on %s.': '更新完成,目前版本:%s。',
		'Already up to date (no changes made).': '已是最新版本(未做任何變更)。',
		'Update timed out. It may still be running in the background; check again shortly.':
			'更新逾時。它可能仍在背景執行,請稍後再檢查一次。',
		'Update failed.': '更新失敗。',
		'Update failed': '更新失敗',
		'Update failed: %s': '更新失敗:%s',
		'Update failed to start': '啟動更新失敗/無回應',
		'Update did not start. No response after 20 seconds — check the log below, or run the update over SSH instead: sh /opt/jbox/update.sh':
			'更新未能啟動,20 秒內沒有任何回應——請查看下方日誌,或改用 SSH 手動執行:sh /opt/jbox/update.sh',
		'Update progress unavailable': '無法讀取更新進度',
		'Cannot read update progress for this session. The update may still be running in the background — this usually means the LuCI session needs to log in again for newly granted permissions to take effect. You can also check directly over SSH: cat /tmp/jbox-update.status':
			'本次工作階段無法讀取更新進度。更新可能仍在背景執行——這通常是因為需要重新登入 LuCI 讓新授予的權限生效。也可以改用 SSH 直接檢視:cat /tmp/jbox-update.status',
		'Recent update log:': '最近的更新日誌:',
		'Update script not found. Run it manually over SSH.': '找不到升級腳本,請透過 SSH 手動執行。',
		'Preparing...': '正在準備…',
		'Selecting fastest download source...': '正在自動選擇最快下載源…',
		'Downloading...': '正在下載…',
		'Source: %s': '下載源:%s',
		'Source attempts: %s': '切源記錄:%s',
		'Verifying checksum...': '正在校驗…',
		'Extracting...': '正在解壓…',
		'Replacing program files (cannot cancel)...': '正在替換程式檔案(無法取消)…',
		'Finishing...': '正在收尾…',
		'Update cancelled.': '更新已取消。',
		'Cancel update': '取消更新',
		'Cancelling...': '正在取消…',
		'Cancellation requested. The update will stop shortly.': '已請求取消,更新將很快停止。',
		'Already in the replacement stage; cannot cancel now.': '已進入替換階段,無法取消。',
		'No update is currently running.': '目前沒有正在執行的更新。',
		'Cancel request failed: %s': '取消請求失敗:%s',
		'Past this point, cancelling is no longer possible.': '進入此階段後將無法取消。',
		'Close': '關閉',
		'Remove Jbox from this router. Services are stopped, DNS and firewall changes are reverted, and the LuCI page disappears after the next refresh.':
			'從這台路由器上移除 Jbox。服務會被停止,DNS 與防火牆變更會被還原,重新整理後本頁面也會消失。',
		'Change port': '修改連接埠',
		'Change panel port': '修改面板連接埠',
		'The panel listens on this port. Changing it restarts the panel if it is running.':
			'面板監聽這個連接埠。修改後如果面板正在執行,會自動重新啟動一次。',
		'Port': '連接埠',
		'Save': '儲存',
		'Enter a port between 1024 and 65535.': '請填 1024-65535 之間的連接埠。',
		'Checking and saving...': '正在檢測連接埠並儲存…',
		'Could not change the port.': '連接埠沒能改成。',
		'Panel port changed to %s and the panel was restarted. New address: %s':
			'面板連接埠已改為 %s,面板已重新啟動。新位址:%s',
		'Panel port changed to %s. New address: %s': '面板連接埠已改為 %s。新位址:%s',
		'Uninstall Jbox': '解除安裝 Jbox',
		'Also delete data (subscriptions, password, rule sets)': '同時刪除資料(訂閱、密碼、規則集)',
		'Keeping data lets a later re-install reuse it. Delete it for a completely fresh start.':
			'保留資料可供日後重新安裝時沿用;要徹底重來就勾選刪除。',
		'This cannot be undone. Continue?': '此操作無法復原,確定要繼續嗎?',
		'Cancel': '取消',
		'Confirm uninstall': '確認解除安裝',
		'Uninstalling...': '正在解除安裝…',
		'Uninstalled. Please refresh the page.': '解除安裝成功,請重新整理網頁。',
		'Back to home page': '回到首頁',
		'Uninstall failed: %s': '解除安裝失敗:%s',
		'Uninstall failed.': '解除安裝失敗。',
		'Recent uninstall log:': '最近的解除安裝日誌:',
		'Stopping services...': '正在停止服務…',
		'Reverting firewall rules...': '正在還原防火牆規則…',
		'Removing init scripts and LuCI files...': '正在刪除啟動指令碼與 LuCI 檔案…',
		'Deleting program files...': '正在刪除程式檔案…',
		'No result yet. The uninstall may still be running in the background — check over SSH: cat /tmp/jbox-uninstall.status':
			'暫時沒有結果。解除安裝可能仍在背景進行——可用 SSH 檢視:cat /tmp/jbox-uninstall.status',
		'Uninstall script not found. Run it manually over SSH.': '找不到解除安裝腳本,請透過 SSH 手動執行。'
	}
};

// 跟随 OpenWrt 的系统语言;非中文一律回落英文。
function detectLang() {
	var raw = '';
	try { if (L && L.env && L.env.lang) raw = String(L.env.lang); } catch (e) { /* ignore */ }
	if (!raw || raw === 'auto') {
		try { raw = String(document.documentElement.lang || ''); } catch (e) { /* ignore */ }
	}
	if (!raw || raw === 'auto') {
		try { raw = String(navigator.language || ''); } catch (e) { /* ignore */ }
	}
	var v = raw.replace(/_/g, '-').toLowerCase();
	if (v.indexOf('zh') !== 0) return 'en';
	if (/hant|tw|hk|mo/.test(v)) return 'zh-Hant';
	return 'zh-Hans';
}

var LANG = detectLang();

function tr(s) {
	var table = I18N[LANG];
	return (table && table[s]) || s;
}

function fmt(s, a, b) {
	var out = tr(s);
	if (a !== undefined) out = out.replace('%s', a);
	if (b !== undefined) out = out.replace('%s', b);
	return out;
}

// ---------------------------------------------------------------------------
// ubus
// ---------------------------------------------------------------------------
var callInitAction = rpc.declare({
	object: 'luci',
	method: 'setInitAction',
	params: [ 'name', 'action' ],
	expect: { result: false }
});

var callInitList = rpc.declare({
	object: 'luci',
	method: 'getInitList',
	params: [ 'name' ],
	expect: { '': {} }
});

// 各版本 luci.getInitList 返回的字段是 {index, enabled}(21.02)或
// {index, stop, enabled}(23.05+)——从来没有 running。用它判断运行态会恒为
// false,两个服务永远显示"已停止"。运行状态改问 procd 自己的 service list
// (21.02+ 均可用),enabled(自启)仍然来自 getInitList。
var callServiceList = rpc.declare({
	object: 'service',
	method: 'list',
	params: [ 'name' ],
	expect: { '': {} }
});

function isRunning(serviceListResult, name) {
	var svc = serviceListResult && serviceListResult[name];
	var instances = svc && svc.instances;
	if (!instances) return false;
	for (var key in instances) {
		if (Object.prototype.hasOwnProperty.call(instances, key) &&
		    instances[key] && instances[key].running === true) {
			return true;
		}
	}
	return false;
}

function serviceState(name) {
	return Promise.all([ callInitList(name), callServiceList(name) ]).then(function (res) {
		var initEntry = res[0][name] || {};
		var state = { enabled: initEntry.enabled === true, running: isRunning(res[1], name) };
		if (name === 'jbox' && state.running) {
			var instances = res[1][name].instances;
			Object.keys(instances).some(function (key) {
				var instance = instances[key];
				var match = instance && instance.running === true && Array.isArray(instance.command) &&
					/^\/opt\/jbox\/bin\/(sing-box|mihomo)$/.exec(instance.command[0]);
				if (!match) return false;
				state.kernel = match[1];
				return true;
			});
		}
		return state;
	}).catch(function () {
		return { enabled: false, running: false };
	});
}

// 按顺序执行一串 init 动作,全部成功才提示成功。内核的「停止」需要 stop + disable
// 两步,所以这里接受数组而不是单个动作。
function act(name, actions) {
	var list = (typeof actions === 'string') ? [ actions ] : actions;
	var chain = Promise.resolve();

	list.forEach(function (action) {
		chain = chain.then(function () {
			return callInitAction(name, action).then(function (ok) {
				if (!ok) {
					throw new Error(tr('init action failed') + ' (' + action + ')');
				}
			});
		});
	});

	return chain.then(function () {
		ui.addNotification(null, E('p', fmt('Action sent: %s %s', name, list.join(' + '))), 'info');
		window.setTimeout(function () { location.reload(); }, 1200);
	}).catch(function (err) {
		ui.addNotification(null, E('p', fmt('Action failed: %s', err.message || err)), 'error');
	});
}

// 内核的「启动 / 重启」和面板里点的一样:先生成配置再启动,auto_redirect 起不来时自动降级成纯 tun。以前直接调
// init 脚本:全新安装还没生成配置时什么都起不来却提示「已发送」(GitHub #299),起不来也不降级(#290)。
// 生成配置要十来秒,rpcd 的 fs.exec 有超时,所以让命令行在后台跑(jbox start --detach),这里每 2 秒问一次
// `jbox start --status`:running = 还在跑,否则是 cli/deploy.mjs 的结果 JSON
var DEPLOY_POLL_MS = 2000;
var DEPLOY_WAIT_MS = 180000;
var coreDeployNotice;

function notifyCoreDeploy(content, type) {
	if (coreDeployNotice) coreDeployNotice.remove();
	coreDeployNotice = ui.addNotification(null, E('p', content), type);
}

function deployCore(target) {
	var start = target ? fs.exec(CLI_PATH, [ 'start', '--detach', target ]) : fs.exec(CLI_PATH, [ 'start', '--detach' ]);
	return start.then(function (res) {
		if (!res || res.code !== 0) {
			throw new Error((res && (res.stderr || res.stdout)) || ('exit ' + (res && res.code)));
		}
	}, function (err) {
		// 这条请求没等到回话(XHR request timed out):老版本命令行派发后台部署的写法会让 rpcd 一直不回(GitHub #469,
		// 见命令行 cmd_start_detach),命令其实已经派发了。状态还是「在部署」就接着等结果;已经跑完的结果分不清是不是
		// 这一次的,不断成败——提示稍后再看,刷新页面让状态跟上(以前直接报「操作失败」,内核却已经起来了)
		return readDeployStatus(target).then(function (res) {
			if (String((res && res.stdout) || '').trim() === 'running') return;
			var uncertain = new Error(err && err.message ? err.message : String(err));
			uncertain.uncertain = true;
			throw uncertain;
		});
	}).then(function () {
		notifyCoreDeploy(tr('Generating the config and starting the core…'), 'info');
		return waitDeploy(Date.now() + DEPLOY_WAIT_MS, target);
	}).then(function (result) {
		if (result === null) {
			notifyCoreDeploy(tr('The core is still starting. Check it in the Jbox panel (Backend) in a moment.'), 'warning');
		} else if (result.ok) {
			notifyCoreDeploy([ tr('Core started.') ].concat(result.warning ? [ ' ', result.warning ] : []), 'info');
		} else {
			notifyCoreDeploy(fmt('The core did not start: %s', result.message || ''), 'error');
		}
		window.setTimeout(function () { location.reload(); }, 1500);
		return true;
	}).catch(function (err) {
		if (err && err.uncertain) {
			notifyCoreDeploy(tr('The core is still starting. Check it in the Jbox panel (Backend) in a moment.'), 'warning');
			window.setTimeout(function () { location.reload(); }, 3000);
			return true;
		}
		notifyCoreDeploy(fmt('Action failed: %s', err.message || err), 'error');
		return false;
	});
}

// 等后台部署结束:返回结果对象 {ok,message,warning};到时限还在跑返回 null
function readDeployStatus(target) {
	var status = target ? fs.exec(CLI_PATH, [ 'start', '--status', target ]) : fs.exec(CLI_PATH, [ 'start', '--status' ]);
	return status.catch(function () { return null; });
}

function waitDeploy(deadline, target) {
	return new Promise(function (resolve) { window.setTimeout(resolve, DEPLOY_POLL_MS); }).then(function () {
		return readDeployStatus(target);
	}).then(function (res) {
		var text = String((res && res.stdout) || '').trim();
		if (text !== 'running' && text !== 'none' && text !== '') {
			try {
				return JSON.parse(text);
			} catch (e) {
				return { ok: false, message: text };
			}
		}
		return Date.now() < deadline ? waitDeploy(deadline, target) : null;
	});
}

// ---------------------------------------------------------------------------
// 版本
// ---------------------------------------------------------------------------
var META_PATH = '/opt/jbox/meta.json';
var REPO = 'liandu2024/Jbox';

function readInstalledVersion() {
	return fs.read(META_PATH).then(function (txt) {
		var meta = JSON.parse(txt);
		return meta && meta.version ? String(meta.version) : null;
	}).catch(function () {
		return null;
	});
}

var KERNEL_NAMES = { 'sing-box': 'sing-box', 'mihomo': 'Mihomo' };

function readKernelInfo() {
	return fs.exec(CLI_PATH, [ 'kernel-info' ]).then(function (res) {
		if (!res || res.code !== 0) return null;
		var info = { kernel: '', versions: {} };
		String(res.stdout || '').split(/\r?\n/).forEach(function (line) {
			var match = /^(kernel|sing-box|mihomo)=([^\s]+)$/.exec(line);
			if (!match) return;
			if (match[1] === 'kernel') info.kernel = match[2];
			else info.versions[match[1]] = match[2];
		});
		return Object.prototype.hasOwnProperty.call(KERNEL_NAMES, info.kernel) ? info : null;
	}).catch(function () {
		return null;
	});
}

// 语义化比较:返回 1 表示 a 比 b 新,-1 表示旧,0 表示相同。
function cmpVersion(a, b) {
	var pa = String(a).replace(/^v/i, '').split(/[.\-+]/);
	var pb = String(b).replace(/^v/i, '').split(/[.\-+]/);
	for (var i = 0; i < Math.max(pa.length, pb.length); i++) {
		var na = parseInt(pa[i], 10), nb = parseInt(pb[i], 10);
		if (isNaN(na)) na = -1;
		if (isNaN(nb)) nb = -1;
		if (na > nb) return 1;
		if (na < nb) return -1;
	}
	return 0;
}

// 检查新版本:先让路由器自己查(jbox check:读 Release 里的组件清单,直连 GitHub 不通就依次换内置镜像,
// 和面板「后端设置」一样由路由器去查),拿不到再退回浏览器直接问 GitHub API。原来只在浏览器里问:浏览器那边
// 不通 GitHub API、或者出口 IP 被 GitHub 限流,就报「无法检查」,哪怕路由器自己各升级渠道都通(GitHub #498)。
// 网络受限时优雅失败,不影响页面其它功能。
function checkLatest() {
	return checkLatestOnRouter().catch(function () { return checkLatestInBrowser(); });
}

// jbox check 输出三行 current= / latest= / status=;查不到时 latest 是空的
function checkLatestOnRouter() {
	return fs.exec(CLI_PATH, [ 'check' ]).then(function (res) {
		var m = /^latest=(v?[0-9][0-9A-Za-z._-]*)\s*$/m.exec((res && res.stdout) || '');
		if (!m) throw new Error('no latest');
		return m[1];
	});
}

function checkLatestInBrowser() {
	return fetch('https://api.github.com/repos/' + REPO + '/releases/latest', {
		headers: { 'Accept': 'application/vnd.github+json' }
	}).then(function (r) {
		if (!r.ok) throw new Error('HTTP ' + r.status);
		return r.json();
	}).then(function (j) {
		if (!j || !j.tag_name) throw new Error('no tag');
		return String(j.tag_name);
	});
}

var CLI_PATH = '/opt/jbox/openwrt/bin/jbox';

// 面板密码:忘了密码的人打开这个页面就能看到(SSH 下敲 jbox 也能看)。面板密码本来就明文存在这台路由器上,
// 能登进 LuCI 的人(root)早已能控制整台机器,这里不多泄露什么。走 fs.exec 调随包的命令行 `jbox password`
// (只读打开面板数据库),需要 ACL 里对该路径的 exec 授权——这条授权是和本功能一起加的,升级时 rpcd 会因
// 权限文件变化而重启、LuCI 要重新登录一次;万一还是旧会话(被拒绝)或命令不在,读不到就不显示,不影响页面其它部分。
// 退出码:0 = stdout 是密码;3 = 还没设置过(首次打开面板时设置);其它 = 读不了。
function readPanelPassword() {
	return fs.exec(CLI_PATH, [ 'password' ]).then(function (res) {
		if (res && res.code === 0) return { state: 'set', password: String(res.stdout || '').replace(/\r?\n$/, '') };
		if (res && res.code === 3) return { state: 'unset' };
		return { state: 'unknown' };
	}).catch(function () { return { state: 'unknown' }; });
}

// 面板端口:唯一来源是 jbox 命令(它读 data/panel-port,没有就是 2026)。页面不自己
// 猜端口——猜错了给出的面板地址就是打不开的那个。
function readPanelPort() {
	return fs.exec(CLI_PATH, [ 'port' ]).then(function (res) {
		if (!res || res.code !== 0) return null;
		var n = parseInt(String(res.stdout || '').trim(), 10);
		return (n > 0 && n < 65536) ? n : null;
	}).catch(function () { return null; });
}

// 改端口:冲突检测、写文件、改防火墙放行规则、面板在跑就重启 —— 全在 jbox port 里做,
// 页面只负责把用户填的数字递进去、把失败原因(脚本写到 stderr 的那句中文)照原样显示。
function setPanelPort(port) {
	return fs.exec(CLI_PATH, [ 'port', String(port) ]).then(function (res) {
		if (res && res.code === 0) {
			return { ok: true, restarted: /restarted=yes/.test(String(res.stdout || '')) };
		}
		var msg = String((res && (res.stderr || res.stdout)) || '').trim();
		return { ok: false, message: msg.split('\n').pop() || '' };
	}).catch(function (err) {
		return { ok: false, message: String(err && err.message || err) };
	});
}

var UNINSTALL_PATH = '/opt/jbox/uninstall.sh';
var UNINSTALL_STATUS_PATH = '/tmp/jbox-uninstall.status';
var UNINSTALL_LOG_PATH = '/tmp/jbox-uninstall.log';
var UNINSTALL_POLL_INTERVAL_MS = 1000;
var UNINSTALL_POLL_TIMEOUT_MS = 180000; // 3 分钟:停服务 + 重载防火墙 + 删几百 MB 的宽松上限

// 卸载走本地脚本(随发布包铺下来的那份),不依赖外网——这个页面存在的意义就是
// 面板/网络出问题时还能操作。fs.exec 需要 ACL 里对该路径的 exec 授权。
//
// 必须带 --detach,理由和更新那边一模一样(见 UPDATE_PATH 定义处的长注释):
// rpcd 的 fs.exec 是一次有超时的 XHR,而卸载要停两个服务、reload 防火墙、删掉
// 几百 MB 程序文件,同步调用必然是 XHR 先超时——页面上就报「卸载失败:XHR
// request timed out」,而后台其实一路删到底,用户还以为失败了去刷新,结果整个
// 插件页都没了(这正是用户报的那一幕)。--detach 让脚本立刻返回,进度改由
// pollUninstall() 轮询状态文件。
function runUninstall(purge) {
	var args = purge ? [ '--detach', '--purge' ] : [ '--detach' ];
	return fs.exec(UNINSTALL_PATH, args).then(function (res) {
		if (!res || res.code !== 0) {
			var detail = (res && (res.stderr || res.stdout)) || ('exit ' + (res ? res.code : '?'));
			throw new Error(String(detail).split('\n').slice(-3).join(' ').trim() || 'failed');
		}
		return res;
	});
}

// uninstall.sh 的 key=value 进度文件,写法与 update.sh 那份同源,字段少一些。
function parseUninstallStatus(txt) {
	var out = { pid: '', stage: '', message: '' };
	String(txt || '').split('\n').forEach(function (line) {
		var i = line.indexOf('=');
		if (i === -1) return;
		var k = line.slice(0, i), v = line.slice(i + 1);
		if (k === 'pid') out.pid = v;
		else if (k === 'stage') out.stage = v;
		else if (k === 'message') out.message = v;
	});
	return out;
}

function uninstallStageText(stage) {
	switch (stage) {
		case 'stopping': return tr('Stopping services...');
		case 'firewall': return tr('Reverting firewall rules...');
		case 'files': return tr('Removing init scripts and LuCI files...');
		case 'removing': return tr('Deleting program files...');
		case 'done': return tr('Finishing...');
		default: return tr('Uninstalling...');
	}
}

// 轮询卸载进度。判成功有两个各自独立的信号,任一成立即可:
//
//  1) 状态文件 stage=done。最准,但不一定读得到——/tmp/jbox-uninstall.status
//     的读权限是这个版本才加进 ACL 的,而 LuCI 会话的 ACL 是登录时一次算好缓存
//     住的(见 readUpdateStatus() 顶部那段说明),升级之后没重新登录的旧会话读它
//     会一直被拒。
//  2) meta.json 没了。它在 removing 阶段随程序文件一起被删,而它的读权限很早就
//     在 ACL 里,任何会话都读得到——所以这条信号对旧会话同样有效,是 1) 的兜底。
//     卸载最后一步还会重启 rpcd,那之后所有 fs.* 都可能失败,同样落到这一条上。
//
// 判失败只有一个信号:stage=failed(uninstall.sh 的 die() 写的)。读不到状态文件
// 本身从不当作失败——它太容易是权限问题,而后台卸载照样在跑,误报"失败"正是这次
// 要修掉的那个毛病。真的超时(3 分钟)就如实说"可能还在后台跑,SSH 去看"。
// 返回的 promise 上挂了 cancel(),用于"根本没触发起来"时立刻停掉轮询,不要让它
// 空转到 3 分钟超时再弹第二个结论出来。
// staleText:开始卸载之前状态文件里就有的内容(没有就传 null)。/tmp 里的状态文件会留到
// 下次重启,上一次卸载失败/被中断后它很可能停在 done——不防的话,这次一按下去,第一轮轮询
// 就读到那句陈年的 done,立刻报"已卸载"(其实什么都还没发生)。所以内容和开工前一字不差
// 时一律当作"还没开始";真跑起来第一件事就是写 starting,内容必然变。
function pollUninstall(onStage, staleText) {
	var started = Date.now();
	var metaGoneStreak = 0;
	var timer = null;
	var finish = null;
	var p = new Promise(function (resolve) {
		finish = function (res) { window.clearInterval(timer); resolve(res); };
		timer = window.setInterval(function () {
			Promise.all([
				fs.read(UNINSTALL_STATUS_PATH).then(function (txt) {
					if (staleText !== null && staleText !== undefined && String(txt) === String(staleText)) return null;
					return parseUninstallStatus(txt);
				}).catch(function () { return null; }),
				fs.read(META_PATH).then(function () { return true; }).catch(function () { return false; })
			]).then(function (r) {
				var status = r[0], metaThere = r[1];
				if (status && status.stage && onStage) onStage(status.stage);
				if (status && status.stage === 'done') {
					finish({ result: 'done' });
					return;
				}
				if (status && status.stage === 'failed') {
					finish({ result: 'failed', message: status.message || '' });
					return;
				}
				// 连着两轮读不到 meta.json 才认——躲开 rpcd 重启瞬间的单次抖动。
				metaGoneStreak = metaThere ? 0 : metaGoneStreak + 1;
				if (metaGoneStreak >= 2) {
					finish({ result: 'done' });
					return;
				}
				if (Date.now() - started > UNINSTALL_POLL_TIMEOUT_MS) {
					finish({ result: 'timeout' });
				}
			});
		}, UNINSTALL_POLL_INTERVAL_MS);
	});
	p.cancel = function () { finish({ result: 'aborted' }); };
	return p;
}

// ---------------------------------------------------------------------------
// 一键更新
//
// rpcd 的 fs.exec 同步等待且有超时,升级却要下载约 80MB,同步调用必然中途
// 超时,所以这里总是带 --detach 调用:update.sh 自己 fork 到后台立即返回,
// 真正的下载/替换在后台独立进程里进行,页面转而轮询 meta.json 的版本号,
// 以及 update.sh 写的日志(用于展示进度/失败详情)。
//
// 根因(已在真机上确认,不再是猜测):即便 --detach 分支本身几乎瞬间返回,
// LuCI 这一侧发起 fs.exec 用的是一次有超时的 XHR——在这台硬件上,这次 XHR
// 会先于 rpcd 真正把响应送回来到达自己的超时,于是 fs.exec 的 promise 以
// "XHR request timed out" reject,即使 --detach 派发和后台 worker 完全正常。
// 旧版把"弹窗该显示什么"、"何时开始轮询状态文件"、"卡死/读不到的兜底计时"
// 统统挂在这个 promise 的 .then()/.catch() 上,于是这次 XHR 超时被直接当成
// "更新失败"报给用户,而真实情况是 /tmp/jbox-update.status 一路推进到
// stage=done——升级本身完全成功,只是弹窗的结论来源问题问错了对象。
//
// 修复不是去调大超时,而是换掉"谁说了算":状态文件才是事实来源。update.sh
// 的 --detach 分支在真正 fork 子进程之前,就已经同步把 stage=starting 写进
// 状态文件(见该脚本 --detach 小节的注释)——这次写入不依赖 fs.exec 的 XHR
// 是否顺利收到响应。所以下面 startUpdate() 里,状态文件轮询(applyStatus/
// progressTimer)与版本号轮询(pollForUpdateCompletion())在调用 runUpdate()
// 的同时就独立起跑,不再等待、也不再依赖这个 promise 结算;runUpdate() 的
// resolve/reject 结果降级为"仅供参考"——只有在 reject 发生、且状态文件完全
// 没有显示出这次更新真的跑起来过的任何证据时(文件不存在,或停在这次调用
// 之前就有的旧 stage 没有任何变化),才把这次 exec 错误当成失败结论的来源;
// 只要状态文件显示出进展或已完成,这个 exec 错误就被当噪音丢弃,交给已经在
// 独立运行的两路轮询给出真正的结论(见 startUpdate() 里 updateObserved 的
// 说明)。
// 2026-10-08 补(GitHub #469 查清):rpcd 不回话是派发写法造成的——worker 直接挂在
// 派发它的 shell 底下(setsid … &)时 rpcd 的 exec 一直不回,套一层子壳 ( … & ) 就
// 立刻返回。update.sh / uninstall.sh / jbox start 的 --detach 都已改成套子壳;
// 这里以状态文件为准的做法照留,老版本脚本照样适用。
// ---------------------------------------------------------------------------
var UPDATE_PATH = '/opt/jbox/update.sh';
var UPDATE_LOG_PATH = '/tmp/jbox-update.log';
var UPDATE_POLL_INTERVAL_MS = 4000;
var UPDATE_POLL_TIMEOUT_MS = 480000; // 8 分钟:78MB 下载 + 解包 + 换文件的宽松上限

// update.sh 的 --detach 分支在真正 fork 子进程之前,就同步把 stage=starting 写进
// 状态文件(见该脚本 --detach 小节的注释,以及上面关于 fs.exec XHR 超时根因的
// 说明)。如果子进程随后因为任何原因没有真正跑起来或者刚起来就死掉(fork 失败、
// rpcd 提前收走了进程组、脚本路径/权限出了问题……),状态文件会永远停在
// starting——只靠上面 8 分钟的总超时,技术上"最终会结束",但用户会盯着一句
// "正在准备…"干等 8 分钟,期间没有任何信息。这里单独给"starting 阶段本身"设一个
// 短得多的兜底超时:轮询到状态文件确实读到了、但 stage 仍是 starting(或空)累计
// 超过这个时长,就不再当成正常进度,转而直接展示一个"启动失败/无响应"的明确结论
// (见 startUpdate() 里 handleStartingStuck() 的说明)。stage 一旦推进到 starting
// 之外的任何阶段(包括 failed/cancelled 这些终态——它们有自己明确的结论,不需要
// 这个兜底),这个计时器就会被重置——正常路径(几秒内就该进入 probing/downloading)
// 不受任何影响。既然状态轮询现在与 fs.exec 完全独立起跑,这个兜底本身就已经能
// 独立兜住"exec 迟迟没有回音"的情形,不再需要一个单独盯着 exec 本身的看门狗
// (旧版曾经加过一个,现已随这次改动一起移除——它的职责被这里和下面
// handleStatusUnreadable() 完全覆盖,继续保留反而会出现三路兜底互相抢结论)。
//
// 这个阈值同时也被复用为另一路独立计时的判定线:状态文件本身读取失败(不是
// "读到了但 stage 还没推进",而是 fs.read 直接被拒绝/出错,典型情况见
// readUpdateStatus() 顶部关于 LuCI 会话级 ACL 的说明)累计超过这个时长,走的是
// handleStatusUnreadable() 那条完全不同的提示,不会被这里的"启动失败"结论
// 冒名——两路计时各自独立、只是共用同一个"多久算异常"的时长判断,见 startUpdate()
// 里 progressTimer 回调对 res.ok 的分支处理。
var STARTING_STUCK_TIMEOUT_MS = 20000; // 20 秒

// update.sh 每秒左右重写一次的进度/取消状态文件,纯 key=value 文本(不是
// JSON——两边都是这么约定的,见 scripts/update.sh 里 write_status() 的注释)。
// 路径与该脚本里 STATUS_PATH 的默认值(TMPDIR 未设置时)保持一致,和
// UPDATE_LOG_PATH 同理硬编码 /tmp——rpcd 环境下 TMPDIR 通常不会被设置。
// 用比"决定成功/失败"的 UPDATE_POLL_INTERVAL_MS 更短的间隔单独轮询它,只用来
// 驱动进度条/取消按钮这些次要 UI,不参与"更新到底成功没有"的判定——那个判定
// 仍然是版本号 + 日志正则那一套(见 pollForUpdateCompletion()),按需求原样保留。
var UPDATE_STATUS_PATH = '/tmp/jbox-update.status';
var UPDATE_STATUS_POLL_INTERVAL_MS = 1000;

// 与 scripts/update.sh 里"可安全取消的阶段"完全对应(见该脚本 check_cancel_
// _and_abort() 调用点的分布)——committing 及之后不再出现在这张表里,取消按钮
// 据此隐藏。
var CANCELLABLE_STAGES = {
	starting: true,
	probing: true,
	downloading: true,
	verifying: true,
	extracting: true
};

// 解析 update.sh 写的 key=value 状态文件:每行"键=剩余全部内容",不按 = 再切
// (message 字段本身不会包含 = ,但即使包含,取"第一个 = 之后的全部"也不会错)。
// bytes/total 只有整数才采信,格式不对就当缺失,交给调用方退化处理,不强行拼出
// 一个可能算错的百分比。
function parseUpdateStatus(txt) {
	var out = {
		pid: '',
		stage: '',
		bytes: null,
		total: null,
		message: '',
		source: '',
		sourceLabel: '',
		speed: null,
		item: '',
		attempts: ''
	};
	String(txt || '').split('\n').forEach(function (line) {
		var i = line.indexOf('=');
		if (i === -1) return;
		var k = line.slice(0, i), v = line.slice(i + 1).replace(/\r$/, '');
		if (k === 'pid') out.pid = v;
		else if (k === 'stage') out.stage = v;
		else if (k === 'bytes') out.bytes = /^[0-9]+$/.test(v) ? parseInt(v, 10) : null;
		else if (k === 'total') out.total = /^[0-9]+$/.test(v) ? parseInt(v, 10) : null;
		else if (k === 'message') out.message = v;
		else if (k === 'source') out.source = v;
		else if (k === 'source_label') out.sourceLabel = v;
		else if (k === 'speed') out.speed = /^[0-9]+$/.test(v) ? parseInt(v, 10) : null;
		else if (k === 'item') out.item = v;
		else if (k === 'attempts') out.attempts = v;
	});
	return out;
}

// 读取失败(rpcd ACL 拒绝、文件暂不存在等)与"读到了但内容为空/还没写出有效
// stage"是两种含义完全不同的情况,不能再像旧版 .catch(() => null) 那样把两者
// 压成同一个 null——真实故障案例证明了这一点:LuCI 的会话在登录时就把该会话
// 能读写哪些 ubus/文件对象一次性算好并缓存下来,之后新增的 ACL 授权不会让已经
// 登录的旧会话跟着变宽(哪怕重启 rpcd 也不会,重启只影响此后新建立的会话)。
// /tmp/jbox-update.status 的读权限是后来才加进 ACL 的,一个跨越了这次权限
// 变更的旧会话读它会一直被拒绝,而读 meta.json(更早就在 ACL 里)照样成功——
// 界面上会出现"版本读得到、状态读不到"这种局部失灵,旧版把这种"读不到"和
// "文件确实还没写出内容"混成同一个 null,调用方没法区分,只能眼睁睁看着进度
// 卡在初始文案。返回值统一三态:{ ok:true, status } 读到了(status.stage 可能
// 是空字符串,代表"读到了但还没来得及写出有效阶段");{ ok:false, error } 读取
// 本身失败,error 原样带出,供调用方在需要时展示细节或据此单独计时(参见
// startUpdate() 里 handleStatusUnreadable() 的用法,与 handleStartingStuck()
// 是两条不冒充彼此结论的独立路径)。
function readUpdateStatus() {
	return fs.read(UPDATE_STATUS_PATH).then(function (txt) {
		return { ok: true, status: parseUpdateStatus(txt), error: null };
	}).catch(function (err) {
		return { ok: false, status: null, error: err };
	});
}

// 阶段 → 展示用的动词短语,不带任何动态数值(百分比/字节数另由 progressDetail()
// 拼在旁边,避免这里的翻译串里塞 3 个 %s——fmt() 只支持替换 2 个)。
function stageText(status) {
	switch (status && status.stage) {
		case 'starting': return tr('Preparing...');
		case 'probing': return tr('Selecting fastest download source...');
		case 'downloading': return tr('Downloading...');
		case 'verifying': return tr('Verifying checksum...');
		case 'extracting': return tr('Extracting...');
		case 'committing': return tr('Replacing program files (cannot cancel)...');
		case 'cancelled': return tr('Update cancelled.');
		case 'failed': return tr('Update failed.');
		case 'done': return tr('Finishing...');
		default: return tr('Starting update...');
	}
}

function formatSpeed(bps) {
	if (bps == null || bps < 0) return '';
	if (bps >= 1048576) return (bps / 1048576).toFixed(1) + ' MB/s';
	if (bps >= 1024) {
		var kb = bps / 1024;
		return (kb >= 10 ? Math.round(kb) : kb.toFixed(1)) + ' KB/s';
	}
	return bps + ' B/s';
}

// downloading 阶段拼出 "12.3 / 78.1 MB (16%) · 2.4 MB/s" 这样的详情行;total 未知(HEAD
// 探测不到 Content-Length)时退化成只显示已下载的字节数,不编造百分比——与
// update.sh 那边"拿不到 total 就传空字符串"的约定对应。failed/cancelled 阶段
// 复述 update.sh 写的 message(它本来就是中文,不查 i18n 表——这和日志尾巴、
// die() 输出一律直接展示中文是同一个既有约定)。
function progressDetail(status) {
	if (!status) return '';
	if (status.stage === 'downloading' && status.bytes != null) {
		var mb = (status.bytes / (1024 * 1024)).toFixed(1);
		var base;
		if (status.total != null && status.total > 0) {
			var totalMb = (status.total / (1024 * 1024)).toFixed(1);
			var pct = Math.min(100, Math.floor(status.bytes / status.total * 100));
			base = mb + ' / ' + totalMb + ' MB (' + pct + '%)';
		} else {
			base = mb + ' MB';
		}
		var spd = formatSpeed(status.speed);
		return spd ? base + ' · ' + spd : base;
	}
	if ((status.stage === 'failed' || status.stage === 'cancelled') && status.message) {
		return status.message;
	}
	return '';
}

// 状态文件读不到时的退路:直接把日志里最后一条 [jbox] 行当进度文案。
// update.sh 打的本来就是给人看的中文("正在下载…""校验通过。""解包…"),不需要另做
// 映射;而日志在真机上被证明是读得到的(失败弹窗里的"最近的更新日志"就是它)。
// 只认带前缀的行,跳过 wget 之类子命令的输出。
function lastProgressLine(logTail) {
	var lines = String(logTail || '').split('\n');
	for (var i = lines.length - 1; i >= 0; i--) {
		var line = lines[i].replace(/^\s+|\s+$/g, '');
		if (line.indexOf('[jbox]') === 0) {
			return line.slice('[jbox]'.length).replace(/^\s+/, '');
		}
	}
	return '';
}

// 判断"当前轮询到的状态是否应该被当成 starting 阶段卡死"的纯函数,不依赖任何
// DOM/LuCI 全局(不摸 ui/fs/window),方便脱离页面渲染单独做单元验证——这台开发机
// 上没有真正的 LuCI 运行环境,页面本身无法渲染,这类纯函数是能被独立验证的最小
// 单元(见本次改动的验收要求)。status 为 null(状态文件还没读到)、或者读到了但
// 缺 stage 字段、或者 stage 就是 'starting',这三种情况一视同仁,都算"还没真正
// 起步",按同一套累计时长计数;调用方(startUpdate() 里的 progressTimer 回调)
// 负责维护 elapsedMs——每次轮询到仍处于上述三种情况就加一个轮询间隔,一旦推进到
// 其它任何阶段(哪怕是 failed/cancelled 这些终态,它们有自己明确的结论)就归零。
// 这里只管"给定当前 status 与累计时长,是否已经越过阈值"这一个判断,不产生任何
// 副作用,也不读写调用方的计时状态——保持纯函数,才能不需要真的跑一遍 20 秒
// 就在单元测试里直接喂 elapsedMs 验证边界。
function isUpdateStartStuck(status, elapsedMs) {
	var stillStarting = !status || !status.stage || status.stage === 'starting';
	return stillStarting && elapsedMs >= STARTING_STUCK_TIMEOUT_MS;
}

// 取消一次正在运行的更新:调用 update.sh --cancel(协作式,不发任何信号——见该
// 脚本对应小节的说明),解析 stdout 第一个词得到三种结局之一。exec 本身失败
// (脚本不存在、ACL 拒绝等)走 reject,和 runUpdate() 同样的
// 错误处理方式(截取 stderr/stdout 最后几行拼进 Error)。
function requestCancel() {
	return fs.exec(UPDATE_PATH, [ '--cancel' ]).then(function (res) {
		if (!res || res.code !== 0) {
			var detail = (res && (res.stderr || res.stdout)) || ('exit ' + (res ? res.code : '?'));
			throw new Error(String(detail).split('\n').slice(-3).join(' ').trim() || 'failed');
		}
		var line = String(res.stdout || '').split('\n')[0];
		return line.replace(/^\s+|\s+$/g, '');
	});
}

// 后台更新全自动选择下载源(直连优先、不通或低速自动回退内置镜像),不再传 --direct/--mirror。
function runUpdate(expectVersion) {
	var args = [ '--detach' ];
	// 把面板刚探到的版本号交给 update.sh(--expect):它据此下载带版本号的资产并在解包后
	// 核对版本;不传的话 update.sh 只能自己探 releases/latest,没有 curl 的路由器上探不到
	// 就退回稳定资产名——加速镜像缓存的上一版同名包会被当成新版装上(2026-09-03 真机踩过)。
	if (typeof expectVersion === 'string' && /^v?[0-9A-Za-z._-]+$/.test(expectVersion))
		args.push('--expect', expectVersion);
	return fs.exec(UPDATE_PATH, args).then(function (res) {
		if (!res || res.code !== 0) {
			var detail = (res && (res.stderr || res.stdout)) || ('exit ' + (res ? res.code : '?'));
			throw new Error(String(detail).split('\n').slice(-3).join(' ').trim() || 'failed');
		}
		return res;
	});
}

// 同 readUpdateStatus():区分"读取失败"与"读到了",理由同上。始终附带 text
// 字段(失败时为空字符串),方便大多数只关心"能展示什么"的调用方直接取用,
// 不必先判断 ok 再决定怎么退化——和旧版把两者都压成一个空字符串相比,唯一的
// 差别只是把 error 也带出来给需要区分的调用方(目前只有极少数调用点关心)。
function readUpdateLogTail() {
	return fs.read(UPDATE_LOG_PATH).then(function (txt) {
		return { ok: true, text: String(txt || '').split('\n').slice(-12).join('\n').replace(/^\s+|\s+$/g, ''), error: null };
	}).catch(function (err) {
		return { ok: false, text: '', error: err };
	});
}

// 轮询直到成功、确认无需升级、脚本报错,或者超时——四种结局都通过 resolve 的
// result 对象表达(不用 reject),调用方只需要看 result.ok / result.noop /
// result.timeout,不必分别处理 resolve 和 reject 两条路径。
function pollForUpdateCompletion(oldVersion, onTick) {
	return new Promise(function (resolve) {
		var elapsed = 0;

		function scheduleNext(logTail) {
			elapsed += UPDATE_POLL_INTERVAL_MS;
			if (elapsed >= UPDATE_POLL_TIMEOUT_MS) {
				resolve({ ok: false, timeout: true, logTail: logTail || '' });
				return;
			}
			window.setTimeout(tick, UPDATE_POLL_INTERVAL_MS);
		}

		function tick() {
			Promise.all([ readInstalledVersion(), readUpdateLogTail(), readUpdateStatus() ]).then(function (res) {
				// 版本号判定(下面这个 if)排在最前面、且完全不看 statusRes——这就是
				// "更新到底成功没有"这个结论对状态文件的读取失败免疫的落地点:哪怕
				// readUpdateStatus() 这次(乃至这次更新期间自始至终)都是 ok:false,
				// 版本号一旦真的变了,这里照样能 resolve 出成功,不依赖状态文件半点
				// 信息。状态文件只在下面 statusRes.ok 为真时,负责一件事:提前给出
				// "已取消"这个终态,免得白等到超时——不参与成功/失败本身的判定。
				var version = res[0], logTail = res[1].text, statusRes = res[2];
				if (onTick) onTick(logTail);
				if (version && version !== oldVersion) {
					resolve({ ok: true, noop: false, version: version, logTail: logTail });
					return;
				}
				// update.sh 在"下载完才发现版本号和当前一致"时会打印这句并正常退出
				// (见脚本里的判断),此时版本号不会变,不能当成超时/失败处理。
				if (/无需升级/.test(logTail)) {
					resolve({ ok: true, noop: true, version: oldVersion, logTail: logTail });
					return;
				}
				// update.sh 的 die() 统一用这个前缀,匹配到就说明脚本已经退出且失败了,
				// 不必再等到超时才告诉用户。
				if (/\[jbox\] 错误:/.test(logTail)) {
					resolve({ ok: false, timeout: false, logTail: logTail });
					return;
				}
				// 状态文件先于日志正则给出"已取消"这个明确结论——用户点了取消按钮,
				// 不该被当成超时或失败处理,单独给一个结局分支。statusRes.ok 为假(这次
				// 读取失败)时天然跳过这个分支、落到下面的 scheduleNext 继续轮询,不会
				// 被误判成"没有取消"——读取失败不代表任何结论,只是这次没读到。
				if (statusRes.ok && statusRes.status && statusRes.status.stage === 'cancelled') {
					resolve({ ok: false, cancelled: true, logTail: logTail });
					return;
				}
				scheduleNext(logTail);
			}).catch(function () {
				scheduleNext('');
			});
		}

		tick();
	});
}

// ---------------------------------------------------------------------------
// 布局
//
// 不用 cbi-page-actions:那是「页面底部」的操作栏(右对齐 + 特定外边距),
// 一页只该出现一次。放进每张卡片会让按钮脱离卡片右飘、压到下一张卡片上。
//
// 四张功能块本该是固定 2×2 网格,但内联样式表达不了媒体查询——早先只能用
// `grid-template-columns: repeat(auto-fit, minmax(340px,1fr))` 打补丁,后果是
// 宽屏上一行能塞下 3 个甚至更多 340px 格子,渲染成 3 列 + 一个孤立的第 4 块,
// 完全不是设计要的 2×2。解法是不再用内联样式硬顶,把一份用 `ob-` 命名空间前缀
// 的 <style> 元素注入渲染树最前面(见 STYLE_CSS,以及 render() 里把它作为
// 返回的 div 的第一个子节点),靠真正的 CSS 类 + 媒体查询把网格锁定成两列,
// 窄屏(<900px,含手机上的 LuCI)collapse 成一列。前缀 `ob-` 是为了在任意 LuCI
// 主题(该页面会在各种主题、包括用户自定义的主题下被访问)里都不会跟主题自带的
// CSS 类同名撞车。颜色同样不写死明暗主题:一律用灰色透明度叠加或 currentColor,
// 只有状态色(在/离线、渠道可用/不可用)用足够高对比度、明暗主题下都能看清的
// 固定色值。
//
// 弹窗(卸载确认、更新失败详情、更新进度)不在这次改版范围内,继续用下面这两个
// 通用内联样式行:它们只是简单的 flex 行,没有网格、不需要媒体查询,原有写法
// 没有问题。
// ---------------------------------------------------------------------------
var ROW = 'display:flex;flex-wrap:wrap;align-items:center;gap:.5em;margin:.4em 0';
var BTNROW = 'display:flex;flex-wrap:wrap;gap:.5em;margin:.8em 0 .2em 0';

// 注入到渲染树最前面的命名空间样式表:所有类名都以 `ob-` 开头,避免和 LuCI
// 主题的 CSS 撞车。服务卡片在同一行时等高，900px 以下改成单列。
var STYLE_CSS =
	// 页面标题行:标题在左、卸载按钮在最右。卸载原本是网格里的第四张卡片,但
	// 那让一个纯破坏性动作占据了和三个日常功能同等的版面权重;现在它退到页面
	// 标题右侧,和 LuCI 各页面把全局动作放标题行的习惯一致。注意这个类是加在
	// <h2> 自己身上、而不是外面再套一层 <div>:主题对页面标题的样式常写成
	// `#maincontent > .container > h2` 这类直接子元素选择器,包一层会让标题
	// 在部分主题下丢掉样式。按钮显式给字号,否则它会继承 h2 的大字号。
	'h2.ob-head{display:flex;flex-wrap:wrap;align-items:center;justify-content:space-between;gap:.75em}' +
	'h2.ob-head .cbi-button{margin-left:auto;font-size:.875rem;font-weight:600;line-height:1.4}' +
	// 标题条和下面的网格共用同一个宽度上限,右边缘才会对齐。主题把 <h2> 画成一条
	// 通栏白条,不限宽的话它会一直顶到窗口右侧,而内容网格停在 1400px,宽屏上右边
	// 缘差出一大截。box-sizing 显式写成 border-box:主题给 h2 加了左右内边距,若
	// 继承到 content-box,这条白条会比网格宽出内边距那么多,仍然对不齐。
	'h2.ob-head,.ob-wrap{max-width:1400px;box-sizing:border-box}' +
	// 标题行里"贴着标题走"的那一组(h2 是说明文字,h3 是状态徽标)。必须自成一个
	// flex 容器:h2/h3 本身是 justify-content:space-between,平铺进去的话中间那项
	// 会被摊到行正中,而不是紧跟标题。
	'.ob-h2-left,.ob-h3-left{display:flex;flex-wrap:wrap;align-items:center;gap:.75em;min-width:0}' +
	// 标题行右端按钮组(升级卡片的「检查更新」)。
	'.ob-h3-right{margin-left:auto;display:flex;flex-wrap:wrap;align-items:center;gap:8px}' +
	// 置灰不可点的兜底:Argon 自带 .cbi-button:disabled(opacity .5 + not-allowed),
	// 但「没有更新时按钮必须是灰的、点不动」是这里的功能要求,不能指望每个主题都
	// 替我们实现。pointer-events:none 连 hover 态一起掐掉,避免灰着却还有悬停高亮。
	'.ob-card h3 .cbi-button:disabled{opacity:.5;cursor:not-allowed;pointer-events:none;box-shadow:none}' +
	// 说明文字显式给字号与字重:它现在长在 <h2> 里,不这么写就会被标题的大号粗体
	// 同化,读起来像第二个标题而不是一句注解。
	'.ob-descr{font-size:.875rem;font-weight:400;opacity:.7;line-height:1.4}' +
	// 副标题末尾那条面板地址:靠 margin-left 和前面的文案分开,而不是在 i18n 词条
	// 里塞一个尾随空格(不可见、编辑时极易丢),中英文冒号后的松紧也能各自合适。
	'.ob-descr a{margin-left:.4em}' +
	'.ob-head-actions{display:flex;flex-wrap:wrap;justify-content:flex-end;align-items:center;gap:8px;max-width:100%;margin-inline-start:auto}' +
	'.ob-pw-btn{vertical-align:baseline}' +
	'.ob-pw-modal code{display:inline-block;margin-left:.4em;padding:2px 8px;border-radius:4px;' +
	'background:rgba(127,127,127,.15);font-size:1.15em;user-select:all}' +
	'.ob-grid{display:grid;grid-template-columns:1fr 1fr;gap:16px;margin-top:12px}' +
	// 卸载卡片撤走后网格只剩三张:两列排布会在右下角留一个空格子。让内容最多的
	// 「Jbox 升级」横跨两列把这个洞填掉(渠道列表另有 max-width 兜着,不会
	// 被拉成横贯全屏的稀疏长条)。
	'.ob-card-wide{grid-column:1/-1}' +
	'@media (max-width:900px){.ob-grid{grid-template-columns:1fr}}' +
	'.ob-card{border:1px solid rgba(127,127,127,.22);border-radius:10px;padding:16px 18px;background:rgba(127,127,127,.04)}' +
	// 卡片标题行:标题在左、版本在右,底下一条横线收口。
	//
	// background/padding/border-radius/box-shadow 这四个是**复位**,不是装饰:
	// 主题会把裸 <h3> 当成"卡片头"来画。Argon 的 cascade.css 里就是
	//   h3{padding:.8755rem 1.25rem;border-radius:.25rem;background:var(--white);
	//      display:block;width:100%}
	// 于是我们卡片里的标题被套上一层白色圆角块,看起来像卡片里又嵌了张卡片。
	// 这些是裸元素选择器(0-0-1),`.ob-card h3` 是 0-1-1、且注入的 <style> 在
	// <body> 里排在主题 <link> 之后,足以压过去,不需要 !important。其它主题若
	// 也按这个套路给标题上底色,同样会被这几条复位掉。
	//
	// 横线用 h3 自己的 border-bottom,而不是再插一个元素:它天然只有 h3 那么宽
	// (卡片内容宽度,不含卡片左右 18px 内边距),不会通栏顶到卡片边缘。
	'.ob-card h3{margin:0 0 12px;padding:0 0 10px;background:none;border:0;border-bottom:1px solid rgba(127,127,127,.22);border-radius:0;box-shadow:none;font-size:1.05em;font-weight:600;display:flex;flex-wrap:wrap;align-items:center;justify-content:space-between;gap:.75em}' +
	// 标题行右侧放按钮时(升级卡片的「检查更新」)必须显式给字号,
	// 否则它会继承 h3 的 1.05em 变成一颗大按钮,把标题行撑歪。
	'.ob-card h3 .cbi-button{font-size:.875rem;font-weight:600;line-height:1.4}' +
	'.ob-card-wide>h3:last-child{margin-bottom:0;padding-bottom:0;border-bottom:0}' +
	'.ob-kernel-select{position:relative;display:inline-flex;max-width:100%}' +
	'.ob-kernel-select select{appearance:none;-webkit-appearance:none;background-image:none;width:auto;max-width:100%;padding-inline-end:2rem}' +
	'.ob-kernel-select select:enabled{cursor:pointer}' +
	'.ob-kernel-select::after{content:"";position:absolute;inset-inline-end:.875rem;top:50%;width:.4rem;height:.4rem;' +
	'border:solid currentColor;border-width:0 1px 1px 0;transform:translateY(-75%) rotate(45deg);opacity:.65;pointer-events:none}' +
	// margin-left:auto 不是为了单行时靠右(space-between 已经做到了),而是为了
	// **换行之后**仍然靠右:卡片一窄,标题 + 状态徽标就占满第一行,版本号被挤到
	// 第二行——那一行只有它一个,没有 auto 就会贴着左边缘,看着像另起了一段。
	'.ob-ver{margin-left:auto;font-size:.85em;font-weight:600;opacity:.75;overflow-wrap:anywhere;text-align:end}' +
	// font-weight/font-size 写死:徽标现在长在 <h3> 里,不写就会继承标题的粗体、
	// 字号也跟着 h3 放大,一行里两种粗体读起来分不出主次。
	'.ob-pill{display:inline-flex;align-items:center;gap:.35em;padding:.15em .65em;border-radius:999px;font-size:.8rem;font-weight:400;border:1px solid currentColor;white-space:nowrap}' +
	'.ob-pill-on{color:#2e9e4f}' +
	'.ob-pill-off{color:#d04a4a}' +
	'.ob-pill-muted{opacity:.7;border-color:rgba(127,127,127,.4)}' +
	'.ob-btns{display:flex;flex-wrap:wrap;gap:8px;margin:14px 0 0}' +
	'.ob-service-card{display:flex;flex-direction:column}' +
	'.ob-service-card>h3{margin-bottom:0}' +
	'.ob-service-card>.ob-btns{margin-top:auto;padding-top:14px}' +
	'.ob-meta{display:flex;flex-wrap:wrap;gap:.5em;align-items:baseline;margin:.4em 0;font-size:.95em}' +
	// 卸载确认里的勾选框和说明文字必须共用一个行高与中线。LuCI 主题通常会给
	// 原生 input/label 追加各自的 margin、line-height,只靠父级 align-items:center
	// 会让勾选框落到文字基线下面,尤其在中文字体和 Windows 浏览器上明显。
	'.ob-purge-row{display:flex!important;align-items:center!important;margin:.4em 0;text-align:left;line-height:22px}' +
	'.ob-purge-label{display:inline-flex!important;align-items:center!important;gap:8px;height:22px!important;margin:0!important;padding:0!important;line-height:22px!important;position:static!important;top:auto!important;transform:none!important;cursor:pointer}' +
	'.ob-purge-box{position:absolute!important;width:1px!important;height:1px!important;margin:-1px!important;padding:0!important;overflow:hidden!important;clip:rect(0 0 0 0)!important;clip-path:inset(50%)!important;white-space:nowrap!important;border:0!important;opacity:0!important}' +
	'.ob-purge-mark{display:inline-flex!important;flex:0 0 22px!important;align-items:center!important;justify-content:center!important;width:22px!important;height:22px!important;box-sizing:border-box!important;border:1px solid rgba(127,127,127,.38)!important;border-radius:4px!important;background:transparent!important;line-height:1!important}' +
	'.ob-purge-box:checked + .ob-purge-mark{border-color:#5c6de0!important;background:#5c6de0!important}' +
	'.ob-purge-box:checked + .ob-purge-mark:after{content:"";display:block!important;width:6px!important;height:11px!important;border:solid #fff!important;border-width:0 2px 2px 0!important;transform:translateY(-1px) rotate(45deg)!important}' +
	'.ob-purge-box:focus-visible + .ob-purge-mark{outline:2px solid currentColor!important;outline-offset:2px!important}' +
	'.ob-purge-text{display:inline-block!important;height:22px!important;line-height:22px!important}';

return view.extend({
	load: function () {
		return Promise.all([
			serviceState('jbox'),
			serviceState('jbox-panel'),
			readInstalledVersion(),
			readKernelInfo(),
			readPanelPort()
		]);
	},

	render: function (data) {
		var core = data[0], panel = data[1], installed = data[2], kernelInfo = data[3];
		var panelPort = data[4] || 2026;
		var panelUrl = 'http://' + window.location.hostname + ':' + panelPort;
		var self = this;

		// 每张卡片是一个自成一体的功能块:状态/控制在上,该组件自己的版本信息(如有)
		// 在下,都装进同一个 .ob-card 容器里——而不是像旧版那样把「版本」拆成页面
		// 末尾单独一张卡片,那样读者要在两张卡片之间来回对应"这个版本号说的是哪个
		// 组件"。升级操作单独成一张「Jbox 升级」卡片,不塞进这里。
		//
		// 内核卡片、面板卡片结构上只有两处不同(面板卡片的状态行多一个跳转链接、
		// 内核卡片的按钮行下面多一句「停止」的说明文字),其余(状态/自启徽标、
		// 启停控制四个按钮)完全一致,所以拆成 statusPills()/serviceButtons() 两个
		// 小工具,分别在下面 render() 返回值里拼装两张卡片,而不是像旧版 serviceCard()
		// 那样塞一堆可选参数把两种结构揉进一个函数。
		function statusPills(st) {
			return [
				E('span', { 'class': 'ob-pill ' + (st.running ? 'ob-pill-on' : 'ob-pill-off') },
					'● ' + (st.running ? tr('running') : tr('stopped'))),
				E('span', { 'class': 'ob-pill ob-pill-muted' },
					tr('Autostart') + ' ' + (st.enabled ? tr('on') : tr('off')))
			];
		}

		// 卡片标题行:标题 + 紧跟其后的状态徽标在左,版本号在右。
		// 徽标必须和标题一起裹进 .ob-h3-left:h3 是 justify-content:space-between,
		// 直接把三者平铺进去的话,徽标会被摊到行正中间,而不是"贴着标题"。
		function cardTitle(title, st, version) {
			return E('h3', {}, [
				E('div', { 'class': 'ob-h3-left' }, [ title ].concat(statusPills(st))),
				E('span', { 'class': 'ob-ver' }, version)
			]);
		}

		var currentKernel = core.kernel || (kernelInfo && kernelInfo.kernel);
		var coreTitle = currentKernel ? fmt('%s core', KERNEL_NAMES[currentKernel]) : tr('Core');
		var kernelVersions = kernelInfo ? kernelInfo.versions : {};
		var kernelVersion = kernelVersions[currentKernel];
		var coreButtons = serviceButtons('jbox', core, [ 'stop', 'disable' ],
			tr('Stopping also turns off autostart (so it stays stopped after a reboot) and restores plain internet access: the IPv6 leak block and the Jbox DNS upstream are removed. The panel stays reachable.'));
		var kernelSelect = E('select', {
			'class': 'cbi-input-select', 'aria-label': tr('Select core'), 'change': function () {
				var target = kernelSelect.value;
				kernelSelect.value = currentKernel || '';
				if (target !== currentKernel && kernelVersions[target]) showKernelSwitchDialog(target);
			}
		}, (currentKernel ? [] : [ E('option', { 'value': '' }, tr('Core information unavailable')) ]).concat(
			Object.keys(KERNEL_NAMES).map(function (kernel) {
				var unavailable = kernel !== currentKernel && !kernelVersions[kernel];
				var option = E('option', { 'value': kernel }, KERNEL_NAMES[kernel] + (unavailable ? ' (' + tr('Unavailable') + ')' : ''));
				option.disabled = unavailable;
				return option;
			})
		));
		kernelSelect.value = currentKernel || '';
		kernelSelect.disabled = !kernelInfo;

		function showKernelSwitchDialog(target) {
			ui.showModal(tr('Switch core'), [
				E('p', {}, fmt('Switch to %s and start it? Network access may briefly be interrupted.', KERNEL_NAMES[target])),
				E('div', { 'class': 'right', 'style': BTNROW }, [
					E('button', { 'class': 'cbi-button', 'click': function () { ui.hideModal(); } }, tr('Cancel')),
					E('button', { 'class': 'cbi-button cbi-button-apply', 'click': ui.createHandlerFn(self, function () {
						ui.hideModal();
						var controls = [ kernelSelect ].concat(Array.from(coreButtons.querySelectorAll('button')));
						controls.forEach(function (control) { control.disabled = true; });
						return deployCore(target).then(function (reloading) {
							if (!reloading) controls.forEach(function (control) { control.disabled = false; });
						});
					}) }, tr('Switch core'))
				])
			]);
		}

		// stopHint:挂在「停止」按钮上的悬停提示。内核的「停止」顺带关掉开机自启,
		// 这件事足够反直觉(停完重启路由器,内核不会自己回来),原本用一段说明文字
		// 摆在卡片里,但那段文字太长、占掉半张卡片,已按要求撤掉。信息本身不能跟着
		// 丢,所以改挂 title:不占版面,想知道的人一悬停就有。
		// extra:接在这排按钮后面的额外按钮(面板卡片用它放「修改端口」)。样式照抄同一排的
		// cbi-button-neutral,不另起一套。
		function serviceButtons(name, st, stopActions, stopHint, extra) {
			var stopAttrs = { 'class': 'cbi-button cbi-button-reset',
				'click': ui.createHandlerFn(self, function () { return act(name, stopActions || 'stop'); }) };
			if (stopHint) stopAttrs.title = stopHint;
			// 内核的启动 / 重启要先生成配置(deployCore);面板的照旧直接调 init 脚本
			var startOrRestart = function (action) {
				return name === 'jbox' ? deployCore() : act(name, action);
			};
			return E('div', { 'class': 'ob-btns' }, [
				E('button', { 'class': 'cbi-button cbi-button-apply',
					'click': ui.createHandlerFn(self, function () { return startOrRestart('start'); }) }, tr('Start')),
				E('button', stopAttrs, tr('Stop')),
				E('button', { 'class': 'cbi-button cbi-button-neutral',
					'click': ui.createHandlerFn(self, function () { return startOrRestart('restart'); }) }, tr('Restart')),
				E('button', { 'class': 'cbi-button cbi-button-neutral',
					'click': ui.createHandlerFn(self, function () {
						return act(name, st.enabled ? 'disable' : 'enable');
					}) }, st.enabled ? tr('Disable autostart') : tr('Enable autostart'))
			].concat(extra || []));
		}

		// 「修改端口」:点开显示当前端口,可以改;保存时由 jbox port 查冲突,冲突就不保存、
		// 把原因显示出来;面板本来在跑的话它会自动重启,所以保存成功后要提示地址变了。
		function showPortDialog() {
			var input = E('input', {
				'class': 'cbi-input-text', 'type': 'text', 'inputmode': 'numeric',
				'style': 'width:8em', 'value': String(panelPort)
			});
			var hint = E('p', { 'style': 'min-height:1.2em;margin:.4em 0 0 0;color:#d04a4a' }, '');
			var save = function () {
				var n = parseInt(String(input.value || '').replace(/[^0-9]/g, ''), 10);
				if (!(n > 0 && n < 65536)) { hint.textContent = tr('Enter a port between 1024 and 65535.'); return; }
				if (n === panelPort) { ui.hideModal(); return; }
				hint.textContent = '';
				hint.style.color = '';
				hint.textContent = tr('Checking and saving...');
				return setPanelPort(n).then(function (res) {
					if (!res.ok) {
						hint.style.color = '#d04a4a';
						hint.textContent = res.message || tr('Could not change the port.');
						return;
					}
					ui.hideModal();
					var url = 'http://' + window.location.hostname + ':' + n;
					var done = res.restarted
						? fmt('Panel port changed to %s and the panel was restarted. New address: %s', String(n), url)
						: fmt('Panel port changed to %s. New address: %s', String(n), url);
					ui.addNotification(null, E('p', {}, done), 'info');
					window.setTimeout(function () { location.reload(); }, 1500);
				});
			};
			ui.showModal(tr('Change panel port'), [
				E('p', {}, tr('The panel listens on this port. Changing it restarts the panel if it is running.')),
				E('div', { 'style': 'display:flex;align-items:center;gap:.6em;margin:.6em 0' }, [
					E('label', {}, tr('Port')), input
				]),
				hint,
				E('div', { 'class': 'right', 'style': BTNROW }, [
					E('button', { 'class': 'cbi-button', 'click': function () { ui.hideModal(); } }, tr('Cancel')),
					E('button', { 'class': 'cbi-button cbi-button-apply',
						'click': ui.createHandlerFn(self, save) }, tr('Save'))
				])
			]);
			input.focus();
			input.select();
		}

		// 「查看密码」:点了才去读(readPanelPassword 走 jbox password)。
		// 三种结果各有各的说法:读到了就显示;还没设置就告诉他去面板首次设置;读不到就说明原因。
		function showPasswordDialog() {
			ui.showModal(tr('Panel password'), [ E('p', { 'class': 'spinning' }, tr('Reading...')) ]);
			return readPanelPassword().then(function (pw) {
				var body;
				if (pw.state === 'set') {
					body = [
						E('p', { 'class': 'ob-pw-modal' }, [ tr('Password:'), E('code', {}, pw.password) ]),
						E('p', { 'style': 'opacity:.75;font-size:90%' }, fmt('Panel address: %s', panelUrl)),
					];
				} else if (pw.state === 'unset') {
					body = [ E('p', {}, fmt('No password yet. Open %s in a browser and set one on first visit.', panelUrl)) ];
				} else {
					body = [ E('p', {}, tr('Could not read the password (the panel database is missing, or the Node runtime is unavailable).')) ];
				}
				body.push(E('div', { 'class': 'right', 'style': BTNROW }, [
					E('button', { 'class': 'cbi-button', 'click': function () { ui.hideModal(); } }, tr('Close'))
				]));
				ui.showModal(tr('Panel password'), body);
			});
		}

		// 触发卸载 + 盯进度 + 报结论。脚本带 --detach 立刻返回,所以这里不等 fs.exec
		// 的结果下结论(它只是"有没有成功触发"的参考):轮询与 exec 并行起跑,由
		// pollUninstall() 给出 done / failed / timeout。
		function startUninstall(purge, staleStatusText) {
			var progress = E('p', { 'class': 'spinning' }, tr('Uninstalling...'));
			ui.showModal(tr('Uninstall Jbox'), [ progress ]);

			var poll = pollUninstall(function (stage) {
				progress.textContent = uninstallStageText(stage);
			}, staleStatusText);
			var polling = poll.then(function (res) {
				if (res.result === 'aborted') return;
				if (res.result === 'done') {
					// 卸载完这个页面就不存在了,再刷新当前地址只会得到一个"找不到"。所以先把地址栏
					// 换成 LuCI 首页(只改地址、不跳转,用户能把成功提示看完),这样他按刷新就直接
					// 落到 OpenWrt 首页;想立刻走的也可以按按钮。
					try { window.history.replaceState({}, '', L.url()); } catch (e) { /* 老浏览器没有就算了 */ }
					ui.showModal(tr('Uninstall Jbox'), [
						E('p', {}, tr('Uninstalled. Please refresh the page.')),
						E('div', { 'class': 'right', 'style': BTNROW }, [
							E('button', { 'class': 'cbi-button cbi-button-apply', 'click': function () {
								window.location.replace(L.url());
							} }, tr('Back to home page'))
						])
					]);
					return;
				}
				// 失败/超时都把日志尾巴摆出来(读得到的话),别让用户只看到一句结论。
				return fs.read(UNINSTALL_LOG_PATH).then(function (t) { return t; }).catch(function () { return ''; })
					.then(function (logTail) {
						ui.hideModal();
						var msg = res.result === 'failed'
							? (res.message ? fmt('Uninstall failed: %s', res.message) : tr('Uninstall failed.'))
							: tr('No result yet. The uninstall may still be running in the background — check over SSH: cat /tmp/jbox-uninstall.status');
						showUpdateFailure(msg, String(logTail || '').split('\n').slice(-12).join('\n'),
							tr('Uninstall Jbox'), tr('Recent uninstall log:'));
					});
			});

			// fs.exec 这一路只用来抓"根本没触发起来"的硬错误(脚本不存在 / ACL 没授
			// exec)。XHR 超时之类不作数——--detach 本来就该秒回,真超时了也让轮询说话。
			runUninstall(purge).catch(function (err) {
				var msg = String(err && err.message || err);
				if (/not found|No such file/i.test(msg)) {
					poll.cancel();
					ui.hideModal();
					ui.addNotification(null, E('p', tr('Uninstall script not found. Run it manually over SSH.')), 'error');
				} else {
					window.console.debug('[jbox] 卸载 fs.exec 报错(通常是 XHR 超时),以状态文件为准:' + msg);
				}
			});

			return polling;
		}

		// 「确认卸载」要等 10 秒才能点:卸载不可撤销,面板那边的「恢复出厂设置」也是这个做法
		var UNINSTALL_DELAY_SECONDS = 10;

		function showUninstallDialog() {
			var purgeBox = E('input', { 'class': 'ob-purge-box', 'type': 'checkbox', 'id': 'ob-purge' });
			var left = UNINSTALL_DELAY_SECONDS;
			var confirmBtn = null;
			var timer = null;
			function stopTimer() { if (timer) { clearInterval(timer); timer = null; } }
			function tick() {
				left -= 1;
				if (!confirmBtn || !confirmBtn.isConnected) { stopTimer(); return; }
				if (left > 0) { confirmBtn.textContent = fmt('%s (%s)', tr('Confirm uninstall'), String(left)); return; }
				stopTimer();
				confirmBtn.disabled = false;
				confirmBtn.textContent = tr('Confirm uninstall');
			}
			ui.showModal(tr('Uninstall Jbox'), [
				// 「卸载到底会发生什么」原本写在卸载卡片的说明里,卡片撤掉后这句话
				// 必须跟着搬进来——否则用户点开确认框只剩一句"不可撤销",不知道
				// 撤销的是什么。
				E('p', {}, tr('Remove Jbox from this router. Services are stopped, DNS and firewall changes are reverted, and the LuCI page disappears after the next refresh.')),
				E('p', {}, tr('This cannot be undone. Continue?')),
				E('div', { 'class': 'ob-purge-row' }, [
					E('label', { 'class': 'ob-purge-label', 'for': 'ob-purge' }, [
						purgeBox,
						E('span', { 'class': 'ob-purge-mark', 'aria-hidden': 'true' }),
						E('span', { 'class': 'ob-purge-text' }, tr('Also delete data (subscriptions, password, rule sets)'))
					])
				]),
				E('p', { 'style': 'opacity:.75;font-size:90%' },
					tr('Keeping data lets a later re-install reuse it. Delete it for a completely fresh start.')),
				E('div', { 'class': 'right', 'style': BTNROW }, [
					E('button', { 'class': 'cbi-button',
						'click': function () { ui.hideModal(); } }, tr('Cancel')),
					(confirmBtn = E('button', { 'class': 'cbi-button cbi-button-negative', 'disabled': '',
						'click': ui.createHandlerFn(self, function () {
							stopTimer();
							var purge = purgeBox.checked === true;
							// 先把"开工前状态文件里已有的内容"抓下来,交给轮询去认陈旧值(见 pollUninstall)
							return fs.read(UNINSTALL_STATUS_PATH).catch(function () { return null; })
								.then(function (staleText) { return startUninstall(purge, staleText); });
						}) }, fmt('%s (%s)', tr('Confirm uninstall'), String(UNINSTALL_DELAY_SECONDS))))
				])
			]);
			timer = setInterval(tick, 1000);
		}

		// 更新失败时把日志尾巴摆出来,而不是让用户面对一句"失败了"猜半天——
		// update.sh 的每一步都用 info()/warn()/die() 打了清楚的中文说明,直接展示即可。
		// title 可选,缺省是通用的"更新失败";starting 阶段卡死那条独立分支
		// (handleStartingStuck(),见下方)会传入一个更具体的标题,让用户一眼就能
		// 区分"根本没启动起来"和"启动之后某一步失败了"这两种情况。不管哪种标题,
		// 弹窗结构都一样(消息 + 日志尾巴 + 关闭按钮),必须始终可关闭——这里的
		// 关闭按钮就是那个不变式的落地点。
		// logLabel 可选:卸载复用这个弹窗,日志那一栏得叫"最近的卸载日志",不能照抄"更新"。
		function showUpdateFailure(msg, logTail, title, logLabel) {
			var body = [ E('p', {}, msg) ];
			if (logTail) {
				body.push(E('p', { 'style': 'font-weight:bold;margin:.6em 0 .2em 0' }, logLabel || tr('Recent update log:')));
				body.push(E('pre', {
					'style': 'max-height:16em;overflow:auto;background:rgba(127,127,127,.08);' +
						'padding:.5em;font-size:85%;white-space:pre-wrap;margin:0'
				}, logTail));
			}
			body.push(E('div', { 'class': 'right', 'style': BTNROW }, [
				E('button', { 'class': 'cbi-button', 'click': function () { ui.hideModal(); } }, tr('Close'))
			]));
			ui.showModal(title || tr('Update failed'), body);
		}

		// 更新走本地脚本(随发布包铺下来的那份,与卸载同理),不依赖外网页面本身
		// 的可用性;总是带 --detach,原因见 runUpdate() 定义处的说明。这里只负责
		// 触发 + 轮询 + 展示进度/结果,真正的下载/校验/换文件全在 update.sh 里。
		function startUpdate(latestVersion) {
			var progressBody = E('p', { 'class': 'spinning' }, tr('Starting update...'));
			var progressSourceEl = E('p', { 'style': 'margin:.2em 0 0 0;font-size:90%;opacity:.8;display:none' }, '');
			var progressDetailEl = E('p', { 'style': 'margin:.2em 0 0 0;font-size:90%;opacity:.8' }, '');
			var progressAttemptsEl = E('p', { 'style': 'margin:.2em 0 0 0;font-size:85%;opacity:.7;word-break:break-all;display:none' }, '');
			var progressBarInner = E('div', {
				'style': 'height:100%;width:0%;background:#2a9d2a;transition:width .3s linear'
			});
			var progressBarOuter = E('div', {
				'style': 'height:6px;background:rgba(127,127,127,.2);border-radius:3px;' +
					'margin:.5em 0;overflow:hidden;display:none'
			}, [ progressBarInner ]);
			// 取消按钮初始隐藏:runUpdate() 的 fs.exec 返回之前,状态文件里可能还是上一次
			// 更新遗留的终态(见 update.sh --detach 分支的说明),这时按不按都没有意义。
			// fs.exec 一返回就开始轮询状态文件,由 applyStatus() 接管这个按钮此后的
			// 显示/隐藏——只要阶段可取消就露出来,不需要在这里预判。
			var cancelBtn = E('button', {
				'class': 'cbi-button cbi-button-negative', 'style': 'display:none',
				'click': ui.createHandlerFn(self, function () { return doCancel(); })
			}, tr('Cancel update'));
			var cancelNote = E('p', {
				'style': 'opacity:.7;font-size:85%;margin:.4em 0 0 0;display:none'
			}, tr('Past this point, cancelling is no longer possible.'));
			var logBox = E('pre', {
				'style': 'max-height:12em;overflow:auto;background:rgba(127,127,127,.08);' +
					'padding:.5em;font-size:85%;white-space:pre-wrap;margin-top:.6em;display:none'
			}, '');
			ui.showModal(fmt('Updating to %s...', latestVersion), [
				progressBody, progressSourceEl, progressDetailEl, progressAttemptsEl, progressBarOuter,
				E('div', { 'style': BTNROW }, [ cancelBtn ]), cancelNote,
				logBox
			]);

			var oldVersion = installed;
			var finished = false;
			var progressTimer = null;

			function stopProgressPolling() {
				if (progressTimer != null) {
					window.clearInterval(progressTimer);
					progressTimer = null;
				}
			}

			// 见 UPDATE_PATH 定义处关于 fs.exec XHR 超时根因的说明:runUpdate() 的
			// resolve/reject 不再是任何结论的直接来源,它 reject 时是否该被当成失败,
			// 取决于状态文件有没有留下"这次调用确实碰过 update.sh"的证据。判定办法:
			// 把这次开始轮询时看到的第一份状态当基线(baselineStatus——不管内容是
			// 什么,哪怕是上一次更新遗留的旧终态,或者文件根本不存在/读不到),此后
			// 只要某一次读到了有效内容、且和这份基线不一样(stage/pid/message/bytes
			// 任一个字段不同,或者基线原本读不到而这次读到了),就说明状态文件被
			// 重新写过——不可能是旧文件,因为 --detach 分支同步写 stage=starting 这
			// 一步不依赖 fs.exec 的 XHR 是否收到响应,只要 update.sh 真的被触发过就
			// 会有这次写入。读取失败本身(current 为 null)从不构成证据,无论是刚好
			// 发生在基线之后的第一次失败,还是之前已经能读、这次恰好读不到——那只是
			// 这次会话的 ACL/网络抖了一下,和"这次更新是否真的跑起来过"无关,不能
			// 反过来当成"有证据"。
			var baselineStatus; // undefined = 还没取到第一份基线;之后是 null 或状态对象
			var updateObserved = false;

			function statusChanged(current, baseline) {
				if (current === null) return false;
				if (baseline === null) return true;
				return current.stage !== baseline.stage || current.pid !== baseline.pid ||
					current.message !== baseline.message || current.bytes !== baseline.bytes ||
					current.source !== baseline.source || current.attempts !== baseline.attempts;
			}

			function noteStatus(statusOrNull) {
				if (baselineStatus === undefined) {
					baselineStatus = statusOrNull;
					return;
				}
				if (!updateObserved && statusChanged(statusOrNull, baselineStatus)) {
					updateObserved = true;
				}
			}

			// 每秒把状态文件里的当前阶段/来源/字节数/速率映射到进度文案 + 进度条 + 取消按钮的
			// 显示状态。committing 及之后的阶段(以及 done/failed/cancelled 这些终态)
			// 都不在 CANCELLABLE_STAGES 里,一旦看到就隐藏取消按钮、露出说明文字——
			// 这就是"取消按钮只在可安全取消的阶段可点"这条要求在页面这一侧的落地点。
			function applyStatus(status) {
				if (finished || !status || !status.stage) return;
				progressBody.textContent = stageText(status);
				var srcText = status.sourceLabel || status.source || '';
				if (srcText) {
					progressSourceEl.style.display = '';
					progressSourceEl.textContent = fmt('Source: %s', srcText);
				} else {
					progressSourceEl.style.display = 'none';
					progressSourceEl.textContent = '';
				}
				var detail = progressDetail(status);
				progressDetailEl.textContent = detail;
				if (status.attempts) {
					progressAttemptsEl.style.display = '';
					progressAttemptsEl.textContent = fmt('Source attempts: %s', status.attempts);
				} else {
					progressAttemptsEl.style.display = 'none';
					progressAttemptsEl.textContent = '';
				}
				if (status.stage === 'downloading' && status.bytes != null && status.total) {
					var pct = Math.min(100, Math.floor(status.bytes / status.total * 100));
					progressBarOuter.style.display = '';
					progressBarInner.style.width = pct + '%';
				} else {
					progressBarOuter.style.display = 'none';
				}
				var cancellable = CANCELLABLE_STAGES.hasOwnProperty(status.stage);
				if (cancellable) {
					cancelBtn.style.display = '';
					cancelNote.style.display = 'none';
				} else {
					cancelBtn.style.display = 'none';
					cancelNote.style.display = '';
				}
			}

			function doCancel() {
				cancelBtn.disabled = true;
				cancelBtn.textContent = tr('Cancelling...');
				return requestCancel().then(function (word) {
					if (word === 'requested') {
						ui.addNotification(null, E('p', tr('Cancellation requested. The update will stop shortly.')), 'info');
						return;
					}
					if (word === 'committing') {
						ui.addNotification(null, E('p', tr('Already in the replacement stage; cannot cancel now.')), 'info');
					} else {
						ui.addNotification(null, E('p', tr('No update is currently running.')), 'info');
					}
					cancelBtn.style.display = 'none';
					cancelNote.style.display = '';
				}).catch(function (err) {
					ui.addNotification(null, E('p', fmt('Cancel request failed: %s', String(err && err.message || err))), 'error');
					cancelBtn.disabled = false;
					cancelBtn.textContent = tr('Cancel update');
				});
			}

			// starting 阶段卡死的独立安全网(见 STARTING_STUCK_TIMEOUT_MS/
			// isUpdateStartStuck() 定义处的说明):一旦触发,直接把这次更新标记为
			// finished、停止两路轮询、收起进度弹窗,换成一个明确的"启动失败/无响应"
			// 结果弹窗——带日志尾巴,并提示可以改走 SSH。之后 pollForUpdateCompletion()
			// 仍会在后台继续跑到它自己的 8 分钟总超时或某个终态,但那时 finished 已经
			// 是 true,下面 .then(result)/.catch(err) 两个收尾分支都会直接短路跳过,
			// 不会把已经展示给用户的这个结论替换掉。
			function handleStartingStuck() {
				if (finished) return;
				finished = true;
				stopProgressPolling();
				ui.hideModal();
				readUpdateLogTail().then(function (logRes) {
					showUpdateFailure(
						tr('Update did not start. No response after 20 seconds — check the log below, or run the update over SSH instead: sh /opt/jbox/update.sh'),
						logRes.text,
						tr('Update failed to start')
					);
				});
			}

			// 状态文件在这次会话里持续读取失败(见 readUpdateStatus() 顶部关于 LuCI
			// 会话级 ACL 的说明),累计到和"启动卡死"同样的 20 秒阈值后触发——但这和
			// handleStartingStuck() 是两个含义完全不同的结论,不能共用那个"启动失败"
			// 弹窗:那样会把"这次会话看不到状态文件"说成"更新根本没跑起来",而已知
			// 的真实故障恰好是反例——状态文件读取失败,但更新其实一路跑完了。这里换
			// 一个措辞诚实的独立提示(读不到 + 最可能的原因 + SSH 退路),并且刻意不把
			// finished 置真、也不调用 ui.hideModal() 之外的任何东西去打断
			// pollForUpdateCompletion():那条轮询只认版本号和日志正则(见 tick()
			// 里的说明),完全不摸这个状态文件,后面一旦真的检测到版本号变化或日志
			// 里的终态,下面 .then(result)/.catch(err) 两个收尾分支依然会把真正的
			// 结论展示出来,自然替换掉这条"暂时读不到"的提示——两条路径各自只负责
			// 自己那部分结论,不会互相打架、也不会有一个提前把另一个的结论吞掉。
			function handleStatusUnreadable() {
				if (finished) return;
				// 必须置 finished:否则稍后 fs.exec 的 XHR 超时会走 catch 分支,再弹一个
				// "更新失败:XHR request timed out" 把这个更准确的结论盖掉(真机上就是
				// 这么发生的)。
				finished = true;
				stopProgressPolling();
				readUpdateLogTail().then(function (logRes) {
					if (finished) return;
					showUpdateFailure(
						tr('Cannot read update progress for this session. The update may still be running in the background — this usually means the LuCI session needs to log in again for newly granted permissions to take effect. You can also check directly over SSH: cat /tmp/jbox-update.status'),
						logRes.text,
						tr('Update progress unavailable')
					);
				});
			}

			var startingElapsedMs = 0;
			var statusReadFailMs = 0;
			var statusUnreadableShown = false;
			// 状态文件是否至少成功读到过一次。没有的话进度就完全没法显示(真机上就是
			// 这样:弹窗一直停在"正在启动更新…"),这时改用日志里的最后一行顶上。
			var statusEverRead = false;

			// 状态轮询(进度文案/进度条/取消按钮,以及"卡在 starting"/"读不到状态"两路
			// 兜底)在这里立即起跑,和下面触发 fs.exec 的 runUpdate() 完全并行——不再
			// 像旧版那样嵌套在 runUpdate().then() 里等它先 resolve。这就是根因修复
			// 本身的落地点:哪怕这次 fs.exec 的 XHR 迟迟不返回、甚至最终超时 reject,
			// 只要 update.sh 真的被触发了,状态文件的变化照样能被看到、进度照样能
			// 展示、两路兜底也照样能独立生效,不再需要一个单独盯 exec 本身的看门狗。
			readUpdateStatus().then(function (res) {
				noteStatus(res.ok ? res.status : null);
				if (res.ok) applyStatus(res.status);
			});

			progressTimer = window.setInterval(function () {
				readUpdateStatus().then(function (res) {
					if (finished || statusUnreadableShown) return;
					noteStatus(res.ok ? res.status : null);
					if (res.ok) {
						// 这次读到了(不管读到的 stage 是什么):说明状态文件对这次会话
						// 是可读的,之前累积的"读取失败"计时不再成立,归零——只有连续
						// 的读取失败才应该攒够阈值触发 handleStatusUnreadable()。
						statusReadFailMs = 0;
						statusEverRead = true;
						applyStatus(res.status);
						var stillStarting = !res.status.stage || res.status.stage === 'starting';
						startingElapsedMs = stillStarting ? startingElapsedMs + UPDATE_STATUS_POLL_INTERVAL_MS : 0;
						if (isUpdateStartStuck(res.status, startingElapsedMs)) {
							handleStartingStuck();
						}
						return;
					}
					// 读取本身失败,和"读到了但还没推进"是两回事——不能计入
					// startingElapsedMs,那样会把"这次会话读不到文件"误判成"更新真的
					// 没启动",走 handleStartingStuck() 给出一个错误的"启动失败"结论。
					// 这里单独累计"读取失败"这另一路时长,过阈值后转去
					// handleStatusUnreadable() 展示一个措辞不同、如实反映"读不到"而
					// 不是"失败了"的提示。
					statusReadFailMs += UPDATE_STATUS_POLL_INTERVAL_MS;
					if (statusReadFailMs >= STARTING_STUCK_TIMEOUT_MS) {
						statusUnreadableShown = true;
						handleStatusUnreadable();
					}
				});
			}, UPDATE_STATUS_POLL_INTERVAL_MS);

			var completion = pollForUpdateCompletion(oldVersion, function (logTail) {
				if (logTail) {
					logBox.style.display = '';
					logBox.textContent = logTail;
				}
				// 状态文件一次都没读成功时的进度退路(见 lastProgressLine 的说明)。
				// 状态文件正常时不插手——那条路径信息更全(阶段/字节数/进度条/取消按钮)。
				if (finished || statusEverRead) return;
				var line = lastProgressLine(logTail);
				if (line) progressBody.textContent = line;
			});

			// fs.exec 本身的结果现在只是参考信息:resolve 时顺手把文案从"正在启动
			// 更新…"换成"更新已开始…";reject 时——见上面 updateObserved 的说明——
			// 只有在状态文件完全没显示出这次调用碰过 update.sh 时才据此报失败(展示
			// 一个带日志尾巴的失败弹窗,和 handleStartingStuck()/handleStatusUnreadable()
			// 用的是同一个 showUpdateFailure());一旦已经有证据(哪怕只是
			// stage=starting 这一下),就把这次 exec 错误当噪音丢弃(典型即已经在真机
			// 上确认过的"XHR request timed out"),交给上面已经独立跑着的两路轮询给出
			// 真正的结论,永远不会把一次健康的更新报成"更新失败"。
			runUpdate(latestVersion).then(function () {
				if (finished) return;
				progressBody.textContent = tr('Update started. This may take a few minutes (about 80MB to download).');
			}).catch(function (err) {
				if (finished) return;
				var msg = String(err && err.message || err);
				// 脚本压根不存在是明确且立即成立的失败,只有这一种情况由 exec 直接下结论。
				if (/not found|No such file/i.test(msg)) {
					finished = true;
					stopProgressPolling();
					ui.hideModal();
					ui.addNotification(null, E('p', tr('Update script not found. Run it manually over SSH.')), 'error');
					return;
				}
				// 其余一律不据此宣判失败。fs.exec 是同步等待的 XHR,而 update.sh 要跑
				// 几分钟,超时是必然会发生的正常现象;真机上就是它把一次完整成功的更新
				// (日志里 v0.1.42 → v0.1.43 一路走完)报成了"更新失败:XHR request
				// timed out"。是否成功的权威依据只有一个:meta.json 里的版本号有没有变,
				// 那由 pollForUpdateCompletion() 独立判定。这里只把 XHR 的错误当噪音记
				// 到控制台,并把文案换成"已在后台运行",继续等真正的结论。
				if (window.console && window.console.debug) {
					window.console.debug('[jbox] fs.exec 的 XHR 出错(通常就是超时),' +
						'不作为更新失败的依据,继续等待版本号判定:', msg);
				}
				progressBody.textContent = tr('Update started. This may take a few minutes (about 80MB to download).');
			});

			return completion.then(function (result) {
				if (finished) return; // 已经被别的路径收尾过,这个迟到的结果不再展示
				finished = true;
				stopProgressPolling();
				ui.hideModal();
				if (result.cancelled) {
					ui.addNotification(null, E('p', tr('Update cancelled.')), 'info');
					return;
				}
				if (!result.ok) {
					var failMsg = result.timeout
						? tr('Update timed out. It may still be running in the background; check again shortly.')
						: tr('Update failed.');
					showUpdateFailure(failMsg, result.logTail);
					return;
				}
				if (result.noop) {
					ui.addNotification(null, E('p', tr('Already up to date (no changes made).')), 'info');
					return;
				}
				ui.addNotification(null, E('p', fmt('Update complete: now on %s.', result.version)), 'info');
				window.setTimeout(function () { location.reload(); }, 1200);
			}).catch(function (err) {
				// pollForUpdateCompletion() 按自己的约定始终 resolve、不 reject(见其
				// 定义处的说明),这里只是防御性兜底,正常不会走到。
				if (finished) return;
				finished = true;
				stopProgressPolling();
				ui.hideModal();
				ui.addNotification(null, E('p', fmt('Update failed: %s', String(err && err.message || err))), 'error');
			});
		}

		function showUpdateDialog(latestVersion) {
			ui.showModal(tr('Confirm update'), [
				// 当前版本 / 新版本摆在最前面:这个弹窗现在是「检查更新」发现新版后
				// 直接弹出来的,用户不再是"看清楚版本号之后自己按下立即更新",两个
				// 版本号必须在弹窗里说清楚,否则他根本不知道要更到哪儿去。
				E('p', { 'style': ROW }, [
					E('span', {}, fmt('Current version: %s', installed || tr('Not installed'))),
					E('span', { 'style': 'opacity:.5' }, '→'),
					E('span', { 'style': 'font-weight:600' }, fmt('New version: %s', latestVersion))
				]),
				E('p', {}, tr('This will stop services and replace program files. The panel will be briefly unavailable. Continue?')),
				E('div', { 'class': 'right', 'style': BTNROW }, [
					E('button', { 'class': 'cbi-button',
						'click': function () { ui.hideModal(); } }, tr('Cancel')),
					E('button', { 'class': 'cbi-button cbi-button-apply',
						'click': ui.createHandlerFn(self, function () { return startUpdate(latestVersion); }) },
						tr('Update now'))
				])
			]);
		}

		// 检查结果作为「Jbox 升级」的副标题挂在标题后面(.ob-descr,和页面副标题
		// 同一套样式),不再单独占底部一行。
		var versionResult = E('span', { 'class': 'ob-descr' }, '');

		var checkBtn = E('button', { 'class': 'cbi-button cbi-button-neutral',
			'click': ui.createHandlerFn(self, function () {
				versionResult.textContent = tr('Checking...');
				return checkLatest().then(function (latest) {
					// 读不到已装版本(meta.json 缺失或损坏)时无从比较,但这本身就说明
					// 这套安装是坏的,重装一遍恰恰是修法——所以照样放行,而不是让人
					// 对着一句"发现新版本"和一颗按不动的灰按钮干瞪眼。
					if (!installed || cmpVersion(latest, installed) > 0) {
						versionResult.textContent = fmt('New version available: %s', latest);
						// 查到新版本就直接把确认框弹出来:决定权在弹窗的「取消 / 立即更新」上。
						showUpdateDialog(latest);
						return;
					}
					versionResult.textContent = tr('Up to date.');
				}).catch(function () {
					versionResult.textContent = tr('Could not check (network unreachable or blocked).');
				});
			}) }, tr('Check for updates'));

		return E('div', {}, [
			// 注入的命名空间样式表必须是渲染树的第一个子节点:render() 每次都返回一棵
			// 全新的树(LuCI 用它整体替换视图容器,不是往旧树上打补丁),所以每次渲染
			// 这里都会重新生成、也只生成这一份 <style>,不会在页面里累积出多份。
			E('style', {}, STYLE_CSS),

			// 卸载按钮挂在页面标题行最右侧(.ob-head,定义见 STYLE_CSS),不再是
			// 网格里的第四张卡片:卸载是整个页面级别的破坏性动作,和「内核」「面板」
			// 「升级」这三个日常功能不是一个量级,给它一张同等大小的卡片既抬高了它的
			// 存在感、也在网格里多占一格。真正的说明与二次确认都在
			// showUninstallDialog() 里,这里只留触发点。
			// 说明文字并进标题行、紧跟标题(.ob-h2-left 把两者绑成一组,道理同
			// .ob-h3-left:h2 也是 space-between,平铺会把说明摊到行正中间)。它原本
			// 是标题下面独立的一段 <p>,只为一句话吃掉一整行。
			E('h2', { 'class': 'ob-head' }, [
				E('div', { 'class': 'ob-h2-left' }, [
					E('span', {}, 'Jbox'),
					// 面板地址跟在副标题末尾:它原本在面板卡片里单独占一行,但那是整个
					// 页面最该被看见的一条信息(完整管理都在面板里),放在副标题里比藏在
					// 第二张卡片中更直接。仍然是可点的链接。文案与链接之间不写空格,靠
					// .ob-descr a 的 margin-left 撑开——中文冒号后跟一个半角空格会显得
					// 松,交给 CSS 控制两种语言下都合适。
					E('span', { 'class': 'ob-descr' }, [
						tr('Full management lives in the Jbox panel:'),
						E('a', { 'href': panelUrl, 'target': '_blank', 'rel': 'noreferrer' }, panelUrl),
						// 密码不再直接印在这一行:谁路过、谁截图都看得见(反馈里的截图基本都带着它)。
						// 改成一个按钮,点了才去取、才弹出来——不点的话密码根本不进这个页面。
					])
				]),
				// 内核选择器和页面级操作放在标题栏右侧。
				E('div', { 'class': 'ob-head-actions' }, [
					E('div', { 'class': 'ob-kernel-select' }, [ kernelSelect ]),
					E('button', {
						'class': 'cbi-button cbi-button-neutral ob-pw-btn',
						'click': ui.createHandlerFn(self, showPasswordDialog)
					}, tr('View password')),
					E('button', { 'class': 'cbi-button cbi-button-negative',
						'click': ui.createHandlerFn(self, function () { return showUninstallDialog(); }) },
						tr('Uninstall Jbox'))
				])
			]),

			// .ob-wrap > .ob-grid 是固定两列、900px 断点收缩成单列的网格(定义见
			// STYLE_CSS),三张自成一体的功能块:第一行内核 + Jbox
			// 面板,第二行 Jbox 升级横跨两列(.ob-card-wide,否则右下角会空一格)。
			// DOM 顺序即视觉顺序(CSS 网格按源码顺序逐行填格,不需要额外的
			// grid-area/order 声明)。卸载不在网格里,它在页面标题行右侧。
			E('div', { 'class': 'ob-wrap' }, [
				E('div', { 'class': 'ob-grid' }, [
					// 「停止」本身就会恢复正常上网(init 脚本的 stop_service 会摘掉 Jbox 写入的
					// dnsmasq 上游、删掉 IPv6 泄漏拦截),所以不再单列一个「紧急停止」按钮——那和
					// 这里的「停止」是同一个动作。把这层保证写成说明挂在按钮下面即可。
					// 内核的「停止」同时关闭开机自启:部署成功会打开自启,若停止不关掉它,坏配置
					// 把网搞断时停了内核、一重启又被拉起来,网再次断掉——那样的「停止」在真正
					// 需要它的场景里是无效的。面板服务不做这件事:面板是唯一的管理入口,它应该
					// 在重启后自己回来。
					E('div', { 'class': 'ob-card ob-service-card' }, [
						cardTitle(E('span', {}, coreTitle), core,
							kernelVersion ? [ currentKernel + '-', E('strong', {}, kernelVersion) ] : tr('Version unavailable')),
						coreButtons
					]),

					// 「Jbox 面板」卡片同理是一个自成一体的功能块:标题行是标题 + 状态
					// 徽标 + 版本号,下面是启停控制。升级操作单独成一张紧跟在后面的「Jbox 升级」卡片
					// (见下方),不再像旧版那样挤进面板卡片里。面板地址也不在这里了——它
					// 挪到了页面副标题(见上方 .ob-descr)。
					E('div', { 'class': 'ob-card ob-service-card' }, [
						cardTitle(E('span', {}, tr('Jbox panel')), panel, installed || tr('Not installed')),
						serviceButtons('jbox-panel', panel, null, null, [
							E('button', { 'class': 'cbi-button cbi-button-neutral',
								'click': ui.createHandlerFn(self, showPortDialog) }, tr('Change port'))
						])
					]),

					// 「Jbox 升级」独立成一张卡片:标题行左侧是标题与检查结果副标题,
					// 右侧保留「检查更新」按钮,升级时自动按直连优先与内置镜像回退选源。
					E('div', { 'class': 'ob-card ob-card-wide' }, [
						E('h3', {}, [
							E('div', { 'class': 'ob-h3-left' }, [
								E('span', {}, tr('Jbox upgrade')),
								versionResult
							]),
							E('div', { 'class': 'ob-h3-right' }, [ checkBtn ])
						])
					])
				])
			])
		]);
	},

	handleSave: null,
	handleSaveApply: null,
	handleReset: null
});
