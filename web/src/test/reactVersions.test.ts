import { expect, it } from 'vitest'
import { packages } from '../../package-lock.json'

const react = packages['node_modules/react'].version
const reactDOM = packages['node_modules/react-dom'].version

it('locks React and its DOM renderer to the same release', () => {
  expect(reactDOM).toBe(react)
})

it('keeps both React type packages on the runtime major', () => {
  // DefinitelyTyped releases patches independently of React.
  const major = react.split('.')[0]
  expect(packages['node_modules/@types/react'].version.split('.')[0]).toBe(major)
  expect(packages['node_modules/@types/react-dom'].version.split('.')[0]).toBe(major)
})
