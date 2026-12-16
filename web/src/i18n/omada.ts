export const omadaEn = {
  'adapters.omada': 'TP-Link Omada · Open API',
  'adapters.omadaHelp': 'Read the first page of up to 100 clients from one site. The controller must serve HTTPS on port 443 with a trusted certificate valid for its IP.',
  'adapters.omadaController': 'Omada ID',
  'adapters.omadaSite': 'Site ID',
  'adapters.omadaIDFormat': 'Use 1–64 letters (A–Z or a–z), digits, underscores or hyphens.',
  'adapters.omadaToken': 'Read-only access token',
  'adapters.omadaTokenHint': 'Paste a short-lived access token scoped to this site. Keep your password, API key and client secret out of this form.',
}

export const omadaZh: Record<keyof typeof omadaEn, string> = {
  'adapters.omada': 'TP-Link Omada · Open API',
  'adapters.omadaHelp': '仅读取指定站点的第一页，最多 100 台客户端。控制器需在 443 端口提供 HTTPS 服务，并使用对该 IP 有效的受信任证书。',
  'adapters.omadaController': 'Omada ID',
  'adapters.omadaSite': '站点 ID',
  'adapters.omadaIDFormat': '请输入 1 至 64 个英文字母、数字、下划线或连字符。',
  'adapters.omadaToken': '只读访问令牌',
  'adapters.omadaTokenHint': '请粘贴仅授权该站点的短期访问令牌。请勿输入密码、API 密钥或客户端密钥。',
}
