import { FC, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Alert,
  Button,
  Content,
  EmptyState,
  EmptyStateBody,
  Form,
  FormGroup,
  FormHelperText,
  HelperText,
  HelperTextItem,
  Label,
  LabelGroup,
  Modal,
  ModalBody,
  ModalFooter,
  ModalHeader,
  ModalVariant,
  PageSection,
  Radio,
  Spinner,
  TextInput,
  Title,
} from '@patternfly/react-core';
import { Table, Tbody, Td, Th, Thead, Tr } from '@patternfly/react-table';
import {
  k8sCreate,
  k8sPatch,
  ResourceLink,
  useAccessReview,
  useK8sWatchResource,
} from '@openshift-console/dynamic-plugin-sdk';
import {
  allowedNamespaces,
  className,
  CONFIG_NAME,
  deviceID,
  DevicePolicy,
  deviceTitle,
  GROUP,
  I18N,
  USBDeviceGVK,
  USBDeviceKind,
  USBRedirectionGVK,
  USBRedirectionKind,
  USBRedirConfigGVK,
  USBRedirConfigKind,
  USBRedirConfigModel,
  VERSION,
} from '../types';

const errorText = (e: unknown) => (e as Error)?.message ?? String(e);

/** Whether the policy is exactly the one this dialog manages for the device at that scope. */
const samePolicy = (p: DevicePolicy, d: USBDeviceKind, bySerial: boolean) =>
  p.vendorID === d.status?.vendorID &&
  p.productID === d.status?.productID &&
  (p.serial ?? '') === (bySerial ? (d.status?.serial ?? '') : '') &&
  !p.nodeName;

const AccessModal: FC<{ device: USBDeviceKind; config: USBRedirConfigKind; onClose: () => void }> = ({
  device,
  config,
  onClose,
}) => {
  const { t } = useTranslation(I18N);
  const serial = device.status?.serial;
  const policies = config.spec?.devicePolicies ?? [];
  const [bySerial, setBySerial] = useState(
    !!serial && !policies.some((p) => samePolicy(p, device, false)),
  );
  const current = (scope: boolean) =>
    policies.find((p) => samePolicy(p, device, scope))?.namespaces.join(', ') ?? '';
  const [value, setValue] = useState(() => current(bySerial));
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string>();

  const save = async () => {
    const namespaces = value
      .split(/[\s,]+/)
      .map((s) => s.trim())
      .filter(Boolean);
    const rest = policies.filter((p) => !samePolicy(p, device, bySerial));
    const next: DevicePolicy[] = namespaces.length
      ? [
          ...rest,
          {
            vendorID: device.status?.vendorID ?? '',
            productID: device.status?.productID,
            ...(bySerial && serial ? { serial } : {}),
            namespaces,
          },
        ]
      : rest;
    setSaving(true);
    setError(undefined);
    try {
      await k8sPatch({
        model: USBRedirConfigModel,
        resource: config,
        data: [
          {
            op: config.spec?.devicePolicies ? 'replace' : 'add',
            path: '/spec/devicePolicies',
            value: next,
          },
        ],
      });
      onClose();
    } catch (e) {
      setError(errorText(e));
      setSaving(false);
    }
  };

  return (
    <Modal isOpen variant={ModalVariant.medium} onClose={onClose}>
      <ModalHeader
        title={t('Access to {{device}}', { device: deviceTitle(device) })}
        description={t(
          'Virtual machines of the projects listed here may use the device. Nobody else can.',
        )}
      />
      <ModalBody>
        <Form onSubmit={(e) => e.preventDefault()}>
          <FormGroup role="radiogroup" label={t('Applies to')} isStack>
            <Radio
              id="usbredir-scope-serial"
              name="usbredir-scope"
              isChecked={bySerial}
              isDisabled={!serial}
              onChange={() => {
                setBySerial(true);
                setValue(current(true));
              }}
              label={t('This device only (serial {{serial}})', { serial: serial || '-' })}
            />
            <Radio
              id="usbredir-scope-model"
              name="usbredir-scope"
              isChecked={!bySerial}
              onChange={() => {
                setBySerial(false);
                setValue(current(false));
              }}
              label={t('Every {{id}} device, on any node', { id: deviceID(device.status) })}
            />
          </FormGroup>
          <FormGroup label={t('Projects')} fieldId="usbredir-namespaces">
            <TextInput id="usbredir-namespaces" value={value} onChange={(_e, v) => setValue(v)} />
            <FormHelperText>
              <HelperText>
                <HelperTextItem>
                  {t('Comma-separated project names, or * for every project. Empty removes access.')}
                </HelperTextItem>
              </HelperText>
            </FormHelperText>
          </FormGroup>
        </Form>
        {error && <Alert variant="danger" isInline title={error} style={{ marginTop: 16 }} />}
      </ModalBody>
      <ModalFooter>
        <Button variant="primary" onClick={save} isDisabled={saving} isLoading={saving}>
          {t('Save')}
        </Button>
        <Button variant="link" onClick={onClose}>
          {t('Cancel')}
        </Button>
      </ModalFooter>
    </Modal>
  );
};

/** Compute > USB devices: what is plugged into the nodes, who may attach it, who has it. */
const USBDevicesPage: FC = () => {
  const { t } = useTranslation(I18N);
  const [devices, loaded, loadError] = useK8sWatchResource<USBDeviceKind[]>({
    groupVersionKind: USBDeviceGVK,
    isList: true,
  });
  const [configs, configsLoaded] = useK8sWatchResource<USBRedirConfigKind[]>({
    groupVersionKind: USBRedirConfigGVK,
    isList: true,
  });
  const [redirections] = useK8sWatchResource<USBRedirectionKind[]>({
    groupVersionKind: USBRedirectionGVK,
    isList: true,
  });
  const [canConfigure] = useAccessReview({
    group: GROUP,
    resource: USBRedirConfigModel.plural,
    verb: 'patch',
  });
  const [editing, setEditing] = useState<USBDeviceKind>();
  const [error, setError] = useState<string>();
  const config = (configs ?? []).find((c) => c.metadata?.name === CONFIG_NAME);

  const enable = async () => {
    setError(undefined);
    try {
      await k8sCreate<USBRedirConfigKind>({
        model: USBRedirConfigModel,
        data: {
          apiVersion: `${GROUP}/${VERSION}`,
          kind: USBRedirConfigModel.kind,
          metadata: { name: CONFIG_NAME },
          spec: {},
        },
      });
    } catch (e) {
      setError(errorText(e));
    }
  };

  const sorted = [...(devices ?? [])].sort((a, b) =>
    (a.metadata?.name ?? '').localeCompare(b.metadata?.name ?? ''),
  );
  const holder = (d: USBDeviceKind) =>
    (redirections ?? []).find((a) => a.status?.deviceName === d.metadata?.name);

  return (
    <>
      <PageSection>
        <Title headingLevel="h1">{t('USB devices')}</Title>
        <Content component="p">
          {t(
            'USB devices plugged into cluster nodes. Allow a project to use a device here; its users then attach it from the USB devices tab of a virtual machine, where it shows up like a locally plugged device.',
          )}
        </Content>
      </PageSection>
      <PageSection>
        {error && <Alert variant="danger" isInline title={error} style={{ marginBottom: 16 }} />}
        {configsLoaded && !config && (
          <Alert
            variant="warning"
            isInline
            title={t('USB redirection is not enabled')}
            style={{ marginBottom: 16 }}
            actionLinks={
              <Button variant="link" isInline onClick={enable} isDisabled={!canConfigure}>
                {t('Enable on all nodes')}
              </Button>
            }
          >
            {t(
              'No USBRedirConfig named "cluster" exists, so no node runs the agent. Enabling starts one agent pod per node; nodes are not reconfigured or rebooted.',
            )}
          </Alert>
        )}
        {config && (
          <Content component="small" style={{ display: 'block', marginBottom: 16 }}>
            {t('Agent ready on {{ready}} of {{desired}} nodes.', {
              ready: config.status?.readyAgents ?? 0,
              desired: config.status?.desiredAgents ?? 0,
            })}{' '}
            <ResourceLink groupVersionKind={USBRedirConfigGVK} name={CONFIG_NAME} inline />
          </Content>
        )}
        {loadError ? (
          <Alert variant="danger" isInline title={t('Unable to list USB devices')}>
            {errorText(loadError)}
          </Alert>
        ) : !loaded ? (
          <Spinner size="lg" />
        ) : sorted.length === 0 ? (
          <EmptyState titleText={t('No USB devices')} headingLevel="h3">
            <EmptyStateBody>
              {t('No USB device is plugged into a node that runs the agent. Hubs are not listed.')}
            </EmptyStateBody>
          </EmptyState>
        ) : (
          <Table aria-label={t('USB devices')} variant="compact">
            <Thead>
              <Tr>
                <Th>{t('Device')}</Th>
                <Th>{t('ID')}</Th>
                <Th>{t('Serial')}</Th>
                <Th>{t('Class')}</Th>
                <Th>{t('Node')}</Th>
                <Th>{t('Port')}</Th>
                <Th>{t('Allowed projects')}</Th>
                <Th>{t('Attached to')}</Th>
                <Th screenReaderText={t('Actions')} />
              </Tr>
            </Thead>
            <Tbody>
              {sorted.map((d) => {
                const st = d.status ?? {};
                const namespaces = allowedNamespaces(d);
                const a = holder(d);
                return (
                  <Tr key={d.metadata?.uid}>
                    <Td dataLabel={t('Device')}>
                      {deviceTitle(d)}
                      <Content component="small">
                        <ResourceLink groupVersionKind={USBDeviceGVK} name={d.metadata?.name} inline />
                      </Content>
                    </Td>
                    <Td dataLabel={t('ID')}>{deviceID(st)}</Td>
                    <Td dataLabel={t('Serial')}>{st.serial || '-'}</Td>
                    <Td dataLabel={t('Class')}>{className(st.deviceClass)}</Td>
                    <Td dataLabel={t('Node')}>
                      {st.nodeName ? <ResourceLink kind="Node" name={st.nodeName} /> : '-'}
                    </Td>
                    <Td dataLabel={t('Port')}>{st.busID}</Td>
                    <Td dataLabel={t('Allowed projects')}>
                      {namespaces.length === 0 ? (
                        <Label color="grey">{t('None')}</Label>
                      ) : (
                        <LabelGroup>
                          {namespaces.map((ns) => (
                            <Label key={ns} color="blue">
                              {ns === '*' ? t('All projects') : ns}
                            </Label>
                          ))}
                        </LabelGroup>
                      )}
                    </Td>
                    <Td dataLabel={t('Attached to')}>
                      {a ? (
                        <>
                          <ResourceLink
                            groupVersionKind={{ group: 'kubevirt.io', version: 'v1', kind: 'VirtualMachine' }}
                            name={a.spec.vmName}
                            namespace={a.metadata?.namespace}
                          />
                          <Label isCompact color={st.redirection ? 'green' : 'blue'}>
                            {st.redirection ? t('Plugged in') : t('Not plugged in')}
                          </Label>
                        </>
                      ) : (
                        '-'
                      )}
                    </Td>
                    <Td isActionCell>
                      <Button
                        variant="secondary"
                        onClick={() => setEditing(d)}
                        isDisabled={!config || !canConfigure}
                      >
                        {t('Edit access')}
                      </Button>
                    </Td>
                  </Tr>
                );
              })}
            </Tbody>
          </Table>
        )}
      </PageSection>
      {editing && config && (
        <AccessModal device={editing} config={config} onClose={() => setEditing(undefined)} />
      )}
    </>
  );
};

export default USBDevicesPage;
