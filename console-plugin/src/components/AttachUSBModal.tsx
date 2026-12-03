import { FC, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Alert,
  Button,
  Form,
  FormGroup,
  Label,
  Modal,
  ModalBody,
  ModalFooter,
  ModalHeader,
  ModalVariant,
  Radio,
  Spinner,
  TextInput,
} from '@patternfly/react-core';
import { Table, Tbody, Td, Th, Thead, Tr } from '@patternfly/react-table';
import { k8sCreate, k8sPatch, useK8sWatchResource } from '@openshift-console/dynamic-plugin-sdk';
import {
  className,
  deviceID,
  DeviceSelector,
  deviceTitle,
  enableUSBRedirectionPatch,
  GROUP,
  hasUSBRedirection,
  I18N,
  isAllowed,
  USBDeviceGVK,
  USBDeviceKind,
  USBRedirectionKind,
  USBRedirectionModel,
  VERSION,
  VirtualMachineModel,
  VMKind,
} from '../types';

type Props = {
  vm: VMKind;
  /** Redirections of the namespace, to show which devices are taken. */
  redirections: USBRedirectionKind[];
  onClose: () => void;
};

const dnsName = (s: string) =>
  s
    .toLowerCase()
    .replace(/[^a-z0-9-]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 63);

/** "Attach USB device" dialog of a virtual machine. */
const AttachUSBModal: FC<Props> = ({ vm, redirections, onClose }) => {
  const { t } = useTranslation(I18N);
  const vmName = vm.metadata?.name ?? '';
  const namespace = vm.metadata?.namespace ?? '';
  const needsEnabling = !hasUSBRedirection(vm);
  const [devices, loaded, loadError] = useK8sWatchResource<USBDeviceKind[]>({
    groupVersionKind: USBDeviceGVK,
    isList: true,
  });
  const [selected, setSelected] = useState<string>();
  const [follow, setFollow] = useState(true);
  const [name, setName] = useState<string>();
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string>();

  const allowed = useMemo(
    () => (devices ?? []).filter((d) => isAllowed(d, namespace)),
    [devices, namespace],
  );
  const hidden = (devices ?? []).length - allowed.length;
  const heldBy = (d: USBDeviceKind) =>
    redirections.find((r) => r.status?.deviceName === d.metadata?.name);
  const device = allowed.find((d) => d.metadata?.name === selected);
  const defaultName = device
    ? dnsName(`${vmName}-${device.status?.product || deviceID(device.status)}`)
    : '';
  const redirectionName = name ?? defaultName;

  const submit = async () => {
    if (!device?.status) return;
    const st = device.status;
    // Following the device survives moving the stick to another port or node; a pinned
    // redirection only ever serves that one port.
    const selector: DeviceSelector = follow
      ? { vendorID: st.vendorID, productID: st.productID, ...(st.serial && { serial: st.serial }) }
      : { name: device.metadata?.name };
    setSubmitting(true);
    setError(undefined);
    try {
      if (needsEnabling) {
        await k8sPatch({
          model: VirtualMachineModel,
          resource: vm,
          data: enableUSBRedirectionPatch(vm),
        });
      }
      await k8sCreate<USBRedirectionKind>({
        model: USBRedirectionModel,
        data: {
          apiVersion: `${GROUP}/${VERSION}`,
          kind: USBRedirectionModel.kind,
          metadata: { name: redirectionName, namespace },
          spec: { vmName, device: selector },
        },
      });
      onClose();
    } catch (e) {
      setError((e as Error)?.message ?? String(e));
      setSubmitting(false);
    }
  };

  return (
    <Modal isOpen variant={ModalVariant.large} onClose={onClose}>
      <ModalHeader
        title={t('Attach USB device')}
        description={t(
          'The device stays plugged into its node and is redirected to {{vm}}, where it shows up like a locally plugged USB device. One virtual machine can have a device at a time.',
          { vm: vmName },
        )}
      />
      <ModalBody>
        {loadError ? (
          <Alert variant="danger" isInline title={t('Unable to list USB devices')}>
            {String((loadError as Error)?.message ?? loadError)}
          </Alert>
        ) : !loaded ? (
          <Spinner size="lg" />
        ) : allowed.length === 0 ? (
          <Alert variant="info" isInline title={t('No USB device is available to this project')}>
            {hidden > 0
              ? t(
                  '{{count}} USB devices are plugged into the cluster, but none is allowed for project {{namespace}}. A cluster administrator grants access under Compute > Hardware devices > USB devices.',
                  { count: hidden, namespace },
                )
              : t('No USB device is plugged into a node that runs the agent.')}
          </Alert>
        ) : (
          <Form onSubmit={(e) => e.preventDefault()}>
            <Table aria-label={t('USB devices')} variant="compact">
              <Thead>
                <Tr>
                  <Th screenReaderText={t('Select')} />
                  <Th>{t('Device')}</Th>
                  <Th>{t('ID')}</Th>
                  <Th>{t('Serial')}</Th>
                  <Th>{t('Class')}</Th>
                  <Th>{t('Node')}</Th>
                  <Th>{t('Port')}</Th>
                </Tr>
              </Thead>
              <Tbody>
                {allowed.map((d, i) => {
                  const holder = heldBy(d);
                  return (
                    <Tr key={d.metadata?.uid}>
                      <Td
                        select={{
                          rowIndex: i,
                          variant: 'radio',
                          isSelected: selected === d.metadata?.name,
                          isDisabled: !!holder,
                          onSelect: () => {
                            setSelected(d.metadata?.name);
                            setName(undefined);
                          },
                        }}
                      />
                      <Td dataLabel={t('Device')}>
                        {deviceTitle(d)}{' '}
                        {holder && (
                          <Label color="orange" isCompact>
                            {t('attached to {{vm}}', { vm: holder.spec.vmName })}
                          </Label>
                        )}
                      </Td>
                      <Td dataLabel={t('ID')}>{deviceID(d.status)}</Td>
                      <Td dataLabel={t('Serial')}>{d.status?.serial || '-'}</Td>
                      <Td dataLabel={t('Class')}>{className(d.status?.deviceClass)}</Td>
                      <Td dataLabel={t('Node')}>{d.status?.nodeName}</Td>
                      <Td dataLabel={t('Port')}>{d.status?.busID}</Td>
                    </Tr>
                  );
                })}
              </Tbody>
            </Table>
            {device && (
              <>
                <FormGroup role="radiogroup" label={t('If the device is moved')} isStack>
                  <Radio
                    id="usbredir-follow"
                    name="usbredir-follow"
                    isChecked={follow}
                    onChange={() => setFollow(true)}
                    label={t('Follow the device')}
                    description={
                      device.status?.serial
                        ? t(
                            'Matches vendor, product and serial number. Keeps working when the device is plugged into another port or another node.',
                          )
                        : t(
                            'Matches vendor and product; this device reports no serial number, so any device of the same model qualifies. Keeps working on another port or node.',
                          )
                    }
                  />
                  <Radio
                    id="usbredir-pin"
                    name="usbredir-follow"
                    isChecked={!follow}
                    onChange={() => setFollow(false)}
                    label={t('Pin to port {{port}} of {{node}}', {
                      port: device.status?.busID,
                      node: device.status?.nodeName,
                    })}
                    description={t('Whatever is plugged into that port. Stops when it is moved.')}
                  />
                </FormGroup>
                <FormGroup label={t('Name')} fieldId="usbredir-name" isRequired>
                  <TextInput
                    id="usbredir-name"
                    value={redirectionName}
                    onChange={(_e, v) => setName(v)}
                  />
                </FormGroup>
                {needsEnabling && (
                  <Alert
                    variant="info"
                    isInline
                    title={t('The virtual machine has to be restarted once')}
                  >
                    {t(
                      'Attaching also enables USB redirection for {{vm}} (clientPassthrough in its configuration). The device is plugged in after the next restart of the virtual machine; later devices need no restart.',
                      { vm: vmName },
                    )}
                  </Alert>
                )}
              </>
            )}
          </Form>
        )}
        {error && (
          <Alert
            variant="danger"
            isInline
            title={t('Could not attach the device')}
            style={{ marginTop: 'var(--pf-t--global--spacer--md)' }}
          >
            {error}
          </Alert>
        )}
      </ModalBody>
      <ModalFooter>
        <Button
          variant="primary"
          onClick={submit}
          isDisabled={!device || !redirectionName || submitting}
          isLoading={submitting}
        >
          {t('Attach')}
        </Button>
        <Button variant="link" onClick={onClose}>
          {t('Cancel')}
        </Button>
      </ModalFooter>
    </Modal>
  );
};

export default AttachUSBModal;
