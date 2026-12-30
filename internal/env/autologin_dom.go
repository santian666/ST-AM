package env

type loginDOMState struct {
	ReadyState        string `json:"readyState"`
	URL               string `json:"url"`
	HasCaptcha        bool   `json:"hasCaptcha"`
	HasComposer       bool   `json:"hasComposer"`
	HasOtpInput       bool   `json:"hasOtpInput"`
	OtpHydrated       bool   `json:"otpHydrated"`
	OtpValue          string `json:"otpValue"`
	HasPasswordInput  bool   `json:"hasPasswordInput"`
	PasswordHydrated  bool   `json:"passwordHydrated"`
	PasswordValueLen  int    `json:"passwordValueLen"`
	HasUsePasswordBtn bool   `json:"hasUsePasswordBtn"`
	HasEmail          bool   `json:"hasEmail"`
	EmailHydrated     bool   `json:"emailHydrated"`
	EmailValue        string `json:"emailValue"`
	SubmitBusy        bool   `json:"submitBusy"`
	HasLoginTrig      bool   `json:"hasLoginTrig"`
	HasLoginWall      bool   `json:"hasLoginWall"`
	AlertText         string `json:"alertText"`
	EmailQuota        string `json:"quota"`
}

const emailSelector = `input[inputmode="email"], input[type="email"], input[autocomplete*="username"], input[aria-label*="邮箱"], input[placeholder*="邮箱"], input[aria-label*="email" i], input[placeholder*="email" i], input[placeholder*="Mobile" i]`
const otpSelector = `input[autocomplete="one-time-code"], input[inputmode="numeric"], input[aria-label*="安全码"], input[aria-label*="安全碼"], input[aria-label*="验证码"], input[aria-label*="驗證碼"], input[placeholder*="验证码"], input[aria-label*="security code" i], input[aria-label*="verification code" i], input[aria-label*="6-digit" i], input[aria-label*="code" i]`
const passwordSelector = `input[type="password"], input[autocomplete="current-password"]`

const jsInspectLoginDOM = `(function(){
	try {
		function vis(el) {
			if (!el) return false;
			if (el.getAttribute('type') === 'hidden' || el.hasAttribute('hidden')) return false;
			var st = window.getComputedStyle(el);
			if (st && (st.visibility === 'hidden' || st.display === 'none')) return false;
			if (window.innerWidth > 10 && window.innerHeight > 10) {
				var r = el.getBoundingClientRect();
				if (r.width <= 0 || r.height <= 0) return false;
			}
			return true;
		}
		function firstVis(sel) {
			var list = document.querySelectorAll(sel);
			for (var i = 0; i < list.length; i++) {
				if (vis(list[i])) return list[i];
			}
			return null;
		}
		function hasReact(el) {
			if (!el) return false;
			var keys = Object.keys(el);
			for (var i = 0; i < keys.length; i++) {
				if (keys[i].indexOf('__react') === 0 || keys[i] === '_valueTracker') return true;
			}
			return false;
		}

		var isNext = !!document.querySelector('script[src*="/_next/"]');
		var domInteractive = (document.readyState === 'interactive' || document.readyState === 'complete');
		var pageComplete = (document.readyState === 'complete');
		var longLoaded = (typeof performance !== 'undefined' && performance.now() > 11000);

		var hasCap = !!firstVis('iframe[src*="captcha" i], iframe[src*="turnstile" i], iframe[src*="arkose" i], iframe[src*="hcaptcha" i]');

		var pwEl = firstVis('` + passwordSelector + `');
		var hasPw = !!pwEl;
		var pwHydrated = hasPw && domInteractive && (hasReact(pwEl) || (!isNext && pageComplete) || (pageComplete && longLoaded));
		var pwValLen = pwEl ? (pwEl.value || '').length : 0;

		var otpEl = !hasPw ? firstVis('` + otpSelector + `') : null;
		var singleDigits = !hasPw ? document.querySelectorAll('input[maxlength="1"]') : [];
		var visSingleCnt = 0;
		var singleVal = '';
		for (var s = 0; s < singleDigits.length; s++) {
			if (vis(singleDigits[s])) {
				visSingleCnt++;
				singleVal += (singleDigits[s].value || '');
			}
		}
		var hasOtp = !hasPw && (!!otpEl || visSingleCnt >= 6);
		var otpHydrated = false;
		var otpVal = '';
		if (visSingleCnt >= 6) {
			otpHydrated = domInteractive && (hasReact(singleDigits[0]) || (!isNext && pageComplete) || (pageComplete && longLoaded));
			otpVal = singleVal.trim();
		} else if (otpEl) {
			otpHydrated = domInteractive && (hasReact(otpEl) || (!isNext && pageComplete) || (pageComplete && longLoaded));
			otpVal = (otpEl.value || '').trim();
		}

		var hasUsePwBtn = false;
		if (!hasPw) {
			var actionBtns = document.querySelectorAll('button, a, [role="button"]');
			for (var p = 0; p < actionBtns.length; p++) {
				if (!vis(actionBtns[p])) continue;
				if (actionBtns[p].getAttribute('type') === 'submit') continue;
				var pt = ((actionBtns[p].innerText || '') + ' ' + (actionBtns[p].getAttribute('aria-label') || '')).trim();
				if (/(show\s+password|hide\s+password|forgot\s+password|reset\s+password|显示密码|隐藏密码|顯示密碼|隱藏密碼|忘记密码|忘記密碼)/i.test(pt)) continue;
				if (/(use\s+password|password\s+instead|log\s*in\s+with\s+password|sign\s*in\s+with\s+password|continue\s+with\s+password|enter\s+password|改为使用密码|改用密码|改用密碼|使用密码|密码登录|密碼登入|代わりにパスワード|비밀번호)/i.test(pt)) {
					hasUsePwBtn = true;
					break;
				}
			}
		}

		var emailEl = (!hasOtp && !hasPw) ? firstVis('` + emailSelector + `') : null;
		var hasEmail = !!emailEl;
		var emailHydrated = hasEmail && domInteractive && (hasReact(emailEl) || (!isNext && pageComplete) || (pageComplete && longLoaded));
		var emailVal = emailEl ? (emailEl.value || '').trim() : '';

		var hasComp = !hasOtp && !hasPw && !hasEmail && !!firstVis('textarea, [contenteditable="true"], [role="textbox"]');

		var submitBtn = firstVis('button[type="submit"]');
		var submitBusy = false;
		if (submitBtn) {
			var bt = (submitBtn.innerText || '').trim().toLowerCase();
			if (submitBtn.getAttribute('aria-busy') === 'true' ||
				bt.indexOf('确认…') >= 0 || bt.indexOf('正在') >= 0 ||
				bt.indexOf('verifying') >= 0 || bt.indexOf('loading') >= 0 || bt.indexOf('sending') >= 0) {
				submitBusy = true;
			} else if (submitBtn.disabled && ((hasEmail && emailVal.length > 3) || (hasOtp && otpVal.length >= 6) || (hasPw && pwValLen > 0))) {
				submitBusy = true;
			}
		}

		var hasTrig = false;
		if (!hasOtp && !hasPw && !hasEmail && !hasComp) {
			var btns = document.querySelectorAll('button, a, [role="button"]');
			for (var j = 0; j < btns.length; j++) {
				if (!vis(btns[j])) continue;
				var t = (btns[j].innerText || btns[j].getAttribute('aria-label') || '').trim();
				if (/^(登录|立即登录|使用邮箱继续|邮箱登录|Log\s*in|Sign\s*in|Continue\s*with\s*email)$/i.test(t)) {
					hasTrig = true;
					break;
				}
			}
		}
		var bodyText = (document.body && document.body.innerText) ? document.body.innerText.slice(0, 4000) : '';
		var alertEl = firstVis('[role="alert"], [aria-live="assertive"]');
		var alertTxt = alertEl ? (alertEl.innerText || '').trim().slice(0, 90) : '';
		if (!alertTxt && (hasPw || hasOtp)) {
			var errMatch = bodyText.match(/(The password you entered is incorrect|Incorrect password|Wrong password|Invalid password|That code didn't work|Invalid code|incorrect code|Try another way|Too many attempts|密码不正确|密码错误|密碼不正確|密碼錯誤|安全码无效|验证码错误|驗證碼錯誤|安全碼無效|尝试次数过多)/i);
			if (errMatch && errMatch[1]) {
				alertTxt = errMatch[1].trim();
			}
		}
		var hasLoginWall = !hasComp && (hasEmail || hasOtp || hasPw || hasTrig || /(Log\s+in\s+or\s+create\s+an\s+account|Sign\s+in\s+to\s+your\s+account|Log\s+in\s+to\s+continue|Enter\s+your\s+password|登录或创建账户|请输入你的密码)/i.test(bodyText));

		return JSON.stringify({
			readyState: document.readyState || '',
			url: location.href || '',
			hasCaptcha: hasCap,
			hasComposer: hasComp,
			hasOtpInput: hasOtp,
			otpHydrated: otpHydrated,
			otpValue: otpVal,
			hasPasswordInput: hasPw,
			passwordHydrated: pwHydrated,
			passwordValueLen: pwValLen,
			hasUsePasswordBtn: hasUsePwBtn,
			hasEmail: hasEmail,
			emailHydrated: emailHydrated,
			emailValue: emailVal,
			submitBusy: submitBusy,
			hasLoginTrig: hasTrig,
			hasLoginWall: hasLoginWall,
			alertText: alertTxt,
			quota: ''
		});
	} catch (e) {
		return '';
	}
})()`

const jsClickLoginTrigger = `(function(){
	var btns = document.querySelectorAll('button, a, [role="button"]');
	for (var i = 0; i < btns.length; i++) {
		var st = window.getComputedStyle(btns[i]);
		if (st && (st.display === 'none' || st.visibility === 'hidden')) continue;
		var t = (btns[i].innerText || btns[i].getAttribute('aria-label') || '').trim();
		if (/^(登录|立即登录|使用邮箱继续|邮箱登录|Log\s*in|Sign\s*in|Continue\s*with\s*email)$/i.test(t)) {
			btns[i].click();
			return 'clicked';
		}
	}
	return '';
})()`

const jsClickUsePasswordInstead = `(function(){
	var btns = document.querySelectorAll('button, a, [role="button"]');
	for (var i = 0; i < btns.length; i++) {
		var el = btns[i];
		if (el.getAttribute('type') === 'submit') continue;
		var st = window.getComputedStyle(el);
		if (st && (st.display === 'none' || st.visibility === 'hidden')) continue;
		if (window.innerWidth > 10 && el.getBoundingClientRect().width <= 0) continue;
		var t = ((el.innerText || '') + ' ' + (el.getAttribute('aria-label') || '')).trim();
		if (/(show\s+password|hide\s+password|forgot\s+password|reset\s+password|显示密码|隐藏密码|顯示密碼|隱藏密碼|忘记密码|忘記密碼)/i.test(t)) continue;
		if (/(use\s+password|password\s+instead|log\s*in\s+with\s+password|sign\s*in\s+with\s+password|continue\s+with\s+password|enter\s+password|改为使用密码|改用密码|改用密碼|使用密码|密码登录|密碼登入|代わりにパスワード|비밀번호)/i.test(t)) {
			el.click();
			return 'clicked';
		}
	}
	return '';
})()`

const jsSwitchPasswordToOTP = `(function(){
	var btns = document.querySelectorAll('button, a, [role="button"]');
	for (var i = 0; i < btns.length; i++) {
		var el = btns[i];
		if (el.getAttribute('type') === 'submit') continue;
		var st = window.getComputedStyle(el);
		if (st && (st.display === 'none' || st.visibility === 'hidden')) continue;
		if (window.innerWidth > 10 && el.getBoundingClientRect().width <= 0) continue;
		var t = ((el.innerText || '') + ' ' + (el.getAttribute('aria-label') || '')).trim();
		if (/(use\s+code|code\s+instead|login\s+code|verification\s+code|send\s+code|get\s+a\s+code|使用安全码|使用验证码|改用安全码|改用验证码|改为使用安全码|改为使用验证码|发送验证码)/i.test(t)) {
			el.click();
			return 'clicked_code';
		}
	}
	for (var j = 0; j < btns.length; j++) {
		var b = btns[j];
		if (b.getAttribute('type') === 'submit') continue;
		var st2 = window.getComputedStyle(b);
		if (st2 && (st2.display === 'none' || st2.visibility === 'hidden')) continue;
		if (window.innerWidth > 10 && b.getBoundingClientRect().width <= 0) continue;
		var tb = ((b.getAttribute('aria-label') || '') + ' ' + (b.innerText || '')).trim();
		if (/^(back|go\s+back|返回|上一步)$/i.test(tb)) {
			b.click();
			return 'clicked_back';
		}
	}
	return '';
})()`

const jsClickResendOTP = `(function(){
	var btns = document.querySelectorAll('button, a, [role="button"]');
	for (var i = 0; i < btns.length; i++) {
		var el = btns[i];
		if (el.getAttribute('type') === 'submit') continue;
		var st = window.getComputedStyle(el);
		if (st && (st.display === 'none' || st.visibility === 'hidden')) continue;
		var t = ((el.innerText || '') + ' ' + (el.getAttribute('aria-label') || '')).trim();
		if (/(resend\s*code|send\s*again|重发安全码|重新发送|重發安全碼|重发验证码)/i.test(t)) {
			el.click();
			return 'clicked';
		}
	}
	return '';
})()`

const jsReactSetterHelper = `
	function vis(el) {
		if (!el) return false;
		if (el.getAttribute('type') === 'hidden' || el.hasAttribute('hidden')) return false;
		var st = window.getComputedStyle(el);
		if (st && (st.visibility === 'hidden' || st.display === 'none')) return false;
		if (window.innerWidth > 10 && window.innerHeight > 10) {
			var r = el.getBoundingClientRect();
			if (r.width <= 0 || r.height <= 0) return false;
		}
		return true;
	}
	function setReactVal(el, val) {
		try { el.focus(); } catch (_) {}
		var desc = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value');
		if (desc && desc.set) desc.set.call(el, val);
		else el.value = val;
		if (el._valueTracker && typeof el._valueTracker.setValue === 'function') {
			el._valueTracker.setValue('');
		}
		el.dispatchEvent(new InputEvent('input', { bubbles: true, cancelable: true, data: val, inputType: 'insertText' }));
		el.dispatchEvent(new Event('change', { bubbles: true, cancelable: true }));
	}
`

const jsFillEmailOnlyFmt = `(function(email){` + jsReactSetterHelper + `
	var list = document.querySelectorAll('` + emailSelector + `');
	var target = null;
	for (var i = 0; i < list.length; i++) {
		if (vis(list[i])) { target = list[i]; break; }
	}
	if (!target) return 'no_input';
	setReactVal(target, email);
	return target.value || '';
})(%s)`

const jsSubmitEmailFormFmt = `(function(email){` + jsReactSetterHelper + `
	var list = document.querySelectorAll('` + emailSelector + `');
	var target = null;
	for (var i = 0; i < list.length; i++) {
		if (vis(list[i])) { target = list[i]; break; }
	}
	if (!target) return 'no_input';
	if ((target.value || '').trim().toLowerCase() !== email.trim().toLowerCase()) {
		setReactVal(target, email);
	}
	var form = target.closest('form');
	var btn = form ? form.querySelector('button[type="submit"]') : document.querySelector('button[type="submit"]');
	if (!btn) {
		var allBtns = document.querySelectorAll('button, [role="button"]');
		for (var j = 0; j < allBtns.length; j++) {
			if (!vis(allBtns[j])) continue;
			var txt = (allBtns[j].innerText || '').trim();
			if (/^(继续|下一步|发送验证码|获取验证码|Continue|Next|Send\s*code)$/i.test(txt)) {
				btn = allBtns[j];
				break;
			}
		}
	}
	if (btn && !btn.disabled) {
		btn.click();
		return 'clicked';
	}
	if (form && typeof form.requestSubmit === 'function') {
		try { form.requestSubmit(); return 'form_submitted'; } catch (_) {}
	}
	target.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', code: 'Enter', keyCode: 13, which: 13, bubbles: true }));
	return 'enter_sent';
})(%s)`

const jsFillPasswordOnlyFmt = `(function(pw){` + jsReactSetterHelper + `
	var cbs = document.querySelectorAll('input[type="checkbox"]');
	for (var c = 0; c < cbs.length; c++) {
		if (vis(cbs[c]) && !cbs[c].checked) cbs[c].click();
	}
	var list = document.querySelectorAll('` + passwordSelector + `');
	var target = null;
	for (var i = 0; i < list.length; i++) {
		if (vis(list[i])) { target = list[i]; break; }
	}
	if (!target) return 'no_pw_input';
	setReactVal(target, pw);
	return String((target.value || '').length);
})(%s)`

const jsSubmitPasswordFormFmt = `(function(pw){` + jsReactSetterHelper + `
	var list = document.querySelectorAll('` + passwordSelector + `');
	var target = null;
	for (var i = 0; i < list.length; i++) {
		if (vis(list[i])) { target = list[i]; break; }
	}
	if (!target) return 'no_pw_input';
	if ((target.value || '') !== pw) {
		setReactVal(target, pw);
	}
	var form = target.closest('form');
	var btn = form ? form.querySelector('button[type="submit"]') : document.querySelector('button[type="submit"]');
	if (!btn) {
		var allBtns = document.querySelectorAll('button, [role="button"]');
		for (var j = 0; j < allBtns.length; j++) {
			if (!vis(allBtns[j])) continue;
			var txt = (allBtns[j].innerText || '').trim();
			if (/^(下一步|登录|继续|Next|Log\s*in|Sign\s*in|Continue)$/i.test(txt)) {
				btn = allBtns[j];
				break;
			}
		}
	}
	if (btn && !btn.disabled) {
		btn.click();
		return 'clicked';
	}
	if (form && typeof form.requestSubmit === 'function') {
		try { form.requestSubmit(); return 'form_submitted'; } catch (_) {}
	}
	target.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', code: 'Enter', keyCode: 13, which: 13, bubbles: true }));
	return 'enter_sent';
})(%s)`

const jsFillOTPOnlyFmt = `(function(code){` + jsReactSetterHelper + `
	var cbs = document.querySelectorAll('input[type="checkbox"]');
	for (var c = 0; c < cbs.length; c++) {
		if (vis(cbs[c]) && !cbs[c].checked) cbs[c].click();
	}
	var singleDigits = [];
	var allNum = document.querySelectorAll('input[maxlength="1"]');
	for (var k = 0; k < allNum.length; k++) {
		if (vis(allNum[k])) singleDigits.push(allNum[k]);
	}
	if (singleDigits.length >= 6 && code.length >= 6) {
		for (var d = 0; d < 6; d++) {
			setReactVal(singleDigits[d], code.charAt(d));
		}
		return 'digits_ok';
	}
	var list = document.querySelectorAll('` + otpSelector + `');
	var target = null;
	for (var i = 0; i < list.length; i++) {
		if (vis(list[i])) { target = list[i]; break; }
	}
	if (!target) return 'no_otp_input';
	setReactVal(target, code);
	return target.value || '';
})(%s)`

const jsSubmitOTPFormFmt = `(function(code){` + jsReactSetterHelper + `
	var list = document.querySelectorAll('` + otpSelector + `');
	var target = null;
	for (var i = 0; i < list.length; i++) {
		if (vis(list[i])) { target = list[i]; break; }
	}
	if (target && (target.value || '').trim() !== code) {
		setReactVal(target, code);
	}
	var btn = document.querySelector('button[type="submit"]');
	if (btn && !btn.disabled) {
		var t = (btn.innerText || '').trim().toLowerCase();
		if (t.indexOf('确认…') < 0 && t.indexOf('正在') < 0 && t.indexOf('verifying') < 0) {
			btn.click();
			return 'clicked';
		}
	}
	return 'already_submitting';
})(%s)`
