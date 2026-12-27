// https://drafts.csswg.org/web-animations-1/#the-animation-interface
// https://drafts.csswg.org/web-animations-1/#extensions-to-the-documentorshadowroot-mixin
(function() {
  const now = () => (globalThis.performance && typeof performance.now === 'function')
    ? performance.now()
    : Date.now();
  const splitList = value => String(value == null ? '' : value).split(',').map(part => part.trim());
  const parseTimeMs = token => {
    const text = String(token == null ? '' : token).trim().toLowerCase();
    if (text.endsWith('ms')) {
      const n = parseFloat(text);
      return Number.isFinite(n) ? n : 0;
    }
    if (text.endsWith('s')) {
      const n = parseFloat(text);
      return Number.isFinite(n) ? n * 1000 : 0;
    }
    const n = parseFloat(text);
    return Number.isFinite(n) ? n : 0;
  };
  const parseIterations = token => {
    const text = String(token == null ? '1' : token).trim().toLowerCase();
    if (text === 'infinite') return Infinity;
    const n = parseFloat(text);
    return Number.isFinite(n) && n > 0 ? n : 1;
  };
  const listValue = (list, index, fallback) => list[index % list.length] ?? fallback;

  const __tbAnimationState = new WeakMap();
  const __tbAnimationRecords = new WeakMap();
  const __tbTransitionRecords = new WeakMap();
  let __tbNextAnimationId = 1;

  const __tbState = animation => __tbAnimationState.get(animation);

  class Animation extends globalThis.EventTarget {
    constructor() {
      super();
      __tbAnimationState.set(this, {
        id: '',
        playState: 'running',
        startTime: now(),
        currentTime: 0,
        duration: 0,
        delay: 0,
        iterations: 1,
        target: null,
        kind: 'animation',
        name: 'animation',
        pseudoElement: '',
        effect: null,
        finished: false,
        finishResolvers: [],
        cssEventSent: false,
      });
      this.onfinish = null;
      this.oncancel = null;
      this.onremove = null;
    }
    get id() { return __tbState(this).id; }
    set id(value) { __tbState(this).id = String(value); }
    get playState() { __tbSync(this); return __tbState(this).playState; }
    get replaceState() { return 'active'; }
    get pending() { return false; }
    get playbackRate() { return 1; }
    set playbackRate(_value) {}
    get startTime() { return __tbState(this).startTime; }
    set startTime(value) { __tbState(this).startTime = Number(value); }
    get currentTime() { __tbSync(this); return __tbState(this).currentTime; }
    set currentTime(value) {
      const state = __tbState(this);
      const time = Number(value);
      if (Number.isFinite(time)) {
        state.currentTime = time;
        state.startTime = now() - time - state.delay;
      }
    }
    get timeline() { return globalThis.document ? globalThis.document.timeline : null; }
    get effect() { return __tbState(this).effect; }
    set effect(value) { __tbState(this).effect = value; }
    get finished() {
      const state = __tbState(this);
      if (state.finished) return Promise.resolve(this);
      return new Promise(resolve => { state.finishResolvers.push(resolve); });
    }
    get ready() { return Promise.resolve(this); }
    finish() {
      const state = __tbState(this);
      if (state.finished) return;
      const end = state.delay + __tbTotal(state);
      state.currentTime = Number.isFinite(end) ? end : 0;
      state.playState = 'finished';
      state.finished = true;
      const event = new Event('finish');
      this.dispatchEvent(event);
      if (typeof this.onfinish === 'function') this.onfinish(event);
      for (const resolve of state.finishResolvers.splice(0)) resolve(this);
      if (state.target && !state.cssEventSent) {
        state.cssEventSent = true;
        __tbDispatchEnd(state);
      }
    }
    cancel() {
      const state = __tbState(this);
      state.playState = 'idle';
      state.finished = true;
      const event = new Event('cancel');
      this.dispatchEvent(event);
      if (typeof this.oncancel === 'function') this.oncancel(event);
      for (const resolve of state.finishResolvers.splice(0)) resolve(this);
    }
    play() { const state = __tbState(this); if (state.finished) return; state.playState = 'running'; }
    pause() { const state = __tbState(this); if (state.finished) return; state.playState = 'paused'; }
    reverse() { this.play(); }
    persist() {}
    commitStyles() {}
    updatePlaybackRate(_rate) {}
  }
  __tbDefineProperty(Animation.prototype, Symbol.toStringTag, {
    value: 'Animation', writable: false, enumerable: false, configurable: true,
  });
  __tbDefineProperty(globalThis, 'Animation', {
    __proto__: null, value: Animation, writable: true, enumerable: false, configurable: true,
  });

  function __tbTotal(state) {
    if (state.iterations === Infinity) return Infinity;
    return Number.isFinite(state.duration) ? state.duration * state.iterations : state.duration;
  }

  function __tbSync(animation) {
    const state = __tbState(animation);
    if (state.finished) return;
    const total = __tbTotal(state);
    const elapsed = Math.max(0, now() - state.startTime - state.delay);
    state.currentTime = Math.min(elapsed, total);
    if (elapsed >= total) {
      state.playState = 'finished';
      state.finished = true;
      const resolvers = state.finishResolvers.splice(0);
      for (const resolve of resolvers) resolve(animation);
    }
  }

  function __tbDispatchEnd(state) {
    const target = state.target;
    if (!target || typeof target.dispatchEvent !== 'function') return;
    const bubbles = true;
    const cancelable = false;
    if (state.kind === 'transition') {
      const event = typeof globalThis.TransitionEvent === 'function'
        ? new globalThis.TransitionEvent('transitionend', {
          propertyName: state.name,
          elapsedTime: Number.isFinite(state.duration) ? state.duration / 1000 : 0,
          pseudoElement: state.pseudoElement || '',
          bubbles,
          cancelable,
        })
        : new Event('transitionend', { bubbles, cancelable });
      target.dispatchEvent(event);
      return;
    }
    const event = typeof globalThis.AnimationEvent === 'function'
      ? new globalThis.AnimationEvent('animationend', {
        animationName: state.name,
        elapsedTime: Number.isFinite(state.duration) ? state.duration / 1000 : 0,
        pseudoElement: state.pseudoElement || '',
        bubbles,
        cancelable,
      })
      : new Event('animationend', { bubbles, cancelable });
    target.dispatchEvent(event);
  }

  function __tbMakeAnimation(fields) {
    const animation = new Animation();
    const state = __tbState(animation);
    Object.assign(state, fields);
    state.id = fields.kind + ':' + fields.name + ':' + (__tbNextAnimationId++);
    const timing = () => ({
      delay: state.delay,
      direction: 'normal',
      duration: state.duration,
      easing: 'linear',
      endDelay: 0,
      fill: 'none',
      iterationStart: 0,
      iterations: state.iterations,
    });
    state.effect = {
      target: state.target,
      pseudoElement: state.pseudoElement || null,
      getTiming: timing,
      getComputedTiming: () => ({ ...timing(), progress: 0, currentIteration: null }),
      updateTiming() {},
    };
    __tbSync(animation);
    return animation;
  }

  function __tbElementAnimations(element) {
    if (!element || typeof element.nodeType !== 'number' || element.nodeType !== 1) return [];
    const style = globalThis.getComputedStyle(element);
    if (!style) return [];
    const records = __tbAnimationRecords.get(element) ?? new Map();
    const animations = [];
    const seen = new Set();
    const names = splitList(style.animationName);
    const durations = splitList(style.animationDuration).map(parseTimeMs);
    const delays = splitList(style.animationDelay).map(parseTimeMs);
    const iterations = splitList(style.animationIterationCount).map(parseIterations);
    for (let i = 0; i < names.length; i++) {
      const name = names[i];
      if (!name || name === 'none') continue;
      const duration = listValue(durations, i, 0);
      if (duration <= 0) continue;
      const delay = listValue(delays, i, 0);
      const iterationCount = listValue(iterations, i, 1);
      const key = 'animation:' + i + ':' + name;
      seen.add(key);
      let record = records.get(key);
      if (!record || record.duration !== duration || record.delay !== delay || record.iterations !== iterationCount) {
        record = { start: now(), duration, delay, iterations: iterationCount, name };
        records.set(key, record);
      }
      animations.push(__tbMakeAnimation({
        kind: 'animation',
        name,
        target: element,
        duration,
        delay,
        iterations: iterationCount,
        startTime: record.start,
      }));
    }
    for (const key of [...records.keys()]) {
      if (!seen.has(key)) records.delete(key);
    }
    __tbAnimationRecords.set(element, records);
    __tbCollectTransitions(element, style, animations);
    return animations;
  }

  function __tbCollectTransitions(element, style, animations) {
    const properties = splitList(style.transitionProperty);
    const durations = splitList(style.transitionDuration).map(parseTimeMs);
    const delays = splitList(style.transitionDelay).map(parseTimeMs);
    let records = __tbTransitionRecords.get(element);
    if (!records) {
      records = new Map();
      __tbTransitionRecords.set(element, records);
    }
    const values = records.__tbValues ?? (records.__tbValues = new Map());
    const seen = new Set();
    for (let i = 0; i < properties.length; i++) {
      const property = properties[i];
      if (!property || property === 'none' || property === 'all') continue;
      const duration = listValue(durations, i, 0);
      if (duration <= 0) continue;
      const delay = listValue(delays, i, 0);
      const value = style.getPropertyValue(property);
      const previous = values.get(property);
      values.set(property, value);
      let record = records.get(property);
      if (previous !== undefined && previous !== value) {
        record = { start: now(), duration, delay, name: property };
        records.set(property, record);
      }
      if (!record) continue;
      const elapsed = now() - record.start;
      if (elapsed >= record.delay + record.duration) {
        records.delete(property);
        continue;
      }
      seen.add(property);
      animations.push(__tbMakeAnimation({
        kind: 'transition',
        name: property,
        target: element,
        duration: record.duration,
        delay: record.delay,
        iterations: 1,
        startTime: record.start,
      }));
    }
    for (const property of [...records.keys()]) {
      if (property !== '__tbValues' && !seen.has(property)) records.delete(property);
    }
  }

  function __tbAnimationsIn(root, includeSubtree) {
    const elements = [];
    if (!root || typeof root.querySelectorAll !== 'function') return elements;
    if (root.nodeType === 1) elements.push(root);
    if (includeSubtree) {
      for (const node of root.querySelectorAll('*')) elements.push(node);
    }
    const animations = [];
    for (const element of elements) {
      for (const animation of __tbElementAnimations(element)) animations.push(animation);
    }
    return animations;
  }

  // https://drafts.csswg.org/web-animations-1/#dom-documentorshadowroot-getanimations
  __tbDefineProperty(Document.prototype, 'getAnimations', {
    value: function() {
      return __tbAnimationsIn(this.documentElement, true);
    },
    writable: true, enumerable: true, configurable: true,
  });
  if (globalThis.ShadowRoot) {
    __tbDefineProperty(ShadowRoot.prototype, 'getAnimations', {
      value: function() {
        return __tbAnimationsIn(this, true);
      },
      writable: true, enumerable: true, configurable: true,
    });
  }
  // https://drafts.csswg.org/web-animations-1/#dom-animatable-getanimations
  __tbDefineProperty(Element.prototype, 'getAnimations', {
    value: function(options) {
      const subtree = !!(options && options.subtree);
      return __tbAnimationsIn(this, subtree);
    },
    writable: true, enumerable: true, configurable: true,
  });

  // https://drafts.csswg.org/web-animations-1/#documenttimeline
  const __tbDocumentTimeline = {
    get currentTime() { return now(); },
  };
  __tbDefineProperty(Document.prototype, 'timeline', {
    get() { return __tbDocumentTimeline; },
    enumerable: true, configurable: true,
  });
})();
