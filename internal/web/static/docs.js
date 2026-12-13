SwaggerUIBundle({
  url: '/openapi.json',
  dom_id: '#swagger-ui',
  validatorUrl: null,
  supportedSubmitMethods: [],
  deepLinking: true,
  displayOperationId: true,
  // The reference never needs a credential.
  plugins: [() => ({
    wrapComponents: {
      authorizeBtn: () => () => null,
      authorizeOperationBtn: () => () => null,
    },
  })],
})
