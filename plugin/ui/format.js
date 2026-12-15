export const date = (time) => {
  if (!time || String(time).startsWith('0001-')) return '未知';
  const parsed = new Date(time);
  return Number.isNaN(parsed.getTime()) ? '未知' : parsed.toLocaleString('zh-CN', {
    year: 'numeric', month: '2-digit', day: '2-digit',
    hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false,
  });
};
