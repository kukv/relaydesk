// jsdom は scrollTo を持たず、呼ぶたびに「Not implemented」を出す。TanStack Router が遷移のたびに呼ぶので何もしない関数にする
window.scrollTo = (() => {}) as typeof window.scrollTo;
