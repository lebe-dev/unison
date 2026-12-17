// CoreBluetooth link of the Bluetooth spike. One process runs a peripheral and
// a central of the same GATT service. The file is compiled only through the
// cgo package that the btspike tag enables.

#import "bridge_btspike.h"

#import <CoreBluetooth/CoreBluetooth.h>
#import <Foundation/Foundation.h>

#include <string.h>

// Service and characteristics of the shared spike contract.
static NSString *const UNBTServiceUUID = @"7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a01";
static NSString *const UNBTMetadataUUID = @"7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a02";
static NSString *const UNBTUplinkUUID = @"7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a03";
static NSString *const UNBTDownlinkUUID = @"7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a04";
static NSString *const UNBTControlUUID = @"7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a05";

// Control opcodes of the shared spike contract.
static const uint8_t UNBTControlHello = 0x01;
static const uint8_t UNBTControlHelloAck = 0x81;
static const uint8_t UNBTControlMTUReport = 0x04;

// Limits of the shared spike contract.
static const int UNBTMinATTPayload = 20;
static const int UNBTMaxATTPayload = 512;
static const int UNBTMaxDatagram = 1452;
static const int UNBTMaxInFlight = 8;
static const int UNBTReassemblySeconds = 10;

// UNBTInboundLimit bounds the fragments waiting for the reader of one side.
static const NSUInteger UNBTInboundLimit = 64;

// UNBTLog writes one diagnostic line to the standard error of the process.
static void UNBTLog(NSString *message) {
  fprintf(stderr, "btspike: %s\n", [message UTF8String]);
}

@class UNBTLink;

static NSMutableDictionary<NSNumber *, UNBTLink *> *gLinks;
static NSLock *gLinksLock;

@interface UNBTLink : NSObject <CBPeripheralManagerDelegate, CBCentralManagerDelegate, CBPeripheralDelegate>
@property(nonatomic, readonly) int linkID;
@property(nonatomic, readonly) int maxWrite;
@property(nonatomic, readonly) int peerPayload;
@property(nonatomic, readonly) NSString *reason;
- (instancetype)initWithID:(int)linkID centralOnly:(BOOL)centralOnly;
- (int)waitUntilReady:(NSDate *)deadline;
- (int)writeSide:(int)side data:(NSData *)data timeout:(int)timeoutMS;
- (int)readSide:(int)side into:(void *)buf cap:(int)cap timeout:(int)timeoutMS;
- (void)shutdownSync;
@end

@implementation UNBTLink {
  dispatch_queue_t _queue;
  NSCondition *_cond;
  CBPeripheralManager *_manager;
  CBCentralManager *_central;
  CBPeripheral *_peripheral;
  CBService *_service;
  CBMutableCharacteristic *_uplink;
  CBMutableCharacteristic *_downlink;
  CBMutableCharacteristic *_control;
  CBCharacteristic *_remoteUplink;
  CBCharacteristic *_remoteDownlink;
  CBCharacteristic *_remoteControl;
  BOOL _advertising;
  BOOL _subscribed;
  BOOL _ready;
  BOOL _closed;
  int _canSend[2];
  NSMutableArray<NSData *> *_inbound[3];
  int _maxWrite;
  int _peerPayload;
  int _reportedPayload;
  int _linkID;
  NSString *_reason;
  BOOL _centralOnly;
  BOOL _downlinkReady;
  BOOL _controlReady;
  BOOL _controlPending;
  int _controlStatus;
}

- (instancetype)initWithID:(int)linkID centralOnly:(BOOL)centralOnly {
  self = [super init];
  if (self == nil) {
    return nil;
  }
  _linkID = linkID;
  _centralOnly = centralOnly;
  _queue = dispatch_queue_create("app.unison.btspike.link", DISPATCH_QUEUE_SERIAL);
  _cond = [[NSCondition alloc] init];
  _canSend[UNBT_SIDE_CENTRAL] = 1;
  _canSend[UNBT_SIDE_PERIPHERAL] = 1;
  _inbound[UNBT_SIDE_CENTRAL] = [NSMutableArray array];
  _inbound[UNBT_SIDE_PERIPHERAL] = [NSMutableArray array];
  _inbound[UNBT_SIDE_CONTROL] = [NSMutableArray array];
  if (!centralOnly) {
    _manager = [[CBPeripheralManager alloc] initWithDelegate:self queue:_queue];
  }
  _central = [[CBCentralManager alloc] initWithDelegate:self queue:_queue];
  return self;
}

- (int)linkID {
  return _linkID;
}

- (int)maxWrite {
  return _maxWrite;
}

- (int)peerPayload {
  return _peerPayload;
}

- (NSString *)reason {
  [_cond lock];
  NSString *copy = [_reason copy];
  [_cond unlock];
  return copy;
}

// fail records the first failure and wakes every waiter.
- (void)fail:(NSString *)reason {
  UNBTLog(reason);
  [_cond lock];
  if (!_closed && _reason == nil) {
    _reason = reason;
  }
  _closed = YES;
  [_cond broadcast];
  [_cond unlock];
}

// waitUntilReady blocks until the central subscribed to the downlink.
- (int)waitUntilReady:(NSDate *)deadline {
  [_cond lock];
  int status = UNBT_OK;
  while (!_ready) {
    if (_closed) {
      status = UNBT_ERR_STATE;
      break;
    }
    if (![_cond waitUntilDate:deadline]) {
      status = UNBT_ERR_TIMEOUT;
      break;
    }
  }
  [_cond unlock];
  return status;
}

- (void)shutdownSync {
  dispatch_sync(_queue, ^{
    [self shutdown];
  });
}

- (void)shutdown {
  _manager.delegate = nil;
  _central.delegate = nil;
  _peripheral.delegate = nil;
  [_manager stopAdvertising];
  [_manager removeAllServices];
  [_central stopScan];
  if (_peripheral != nil) {
    [_central cancelPeripheralConnection:_peripheral];
  }
  _peripheral = nil;
  [_cond lock];
  _closed = YES;
  [_inbound[UNBT_SIDE_CENTRAL] removeAllObjects];
  [_inbound[UNBT_SIDE_PERIPHERAL] removeAllObjects];
  [_inbound[UNBT_SIDE_CONTROL] removeAllObjects];
  [_cond broadcast];
  [_cond unlock];
}

// metadataValue returns the eight metadata bytes of the shared contract.
- (NSData *)metadataValue {
  uint8_t bytes[8] = {
      1,                                // version
      0,                                // flags
      0, UNBTMinATTPayload,             // minimum ATT payload, big endian
      UNBTMaxDatagram >> 8, UNBTMaxDatagram & 0xff, // maximum datagram, big endian
      UNBTMaxInFlight,                  // incomplete datagrams
      UNBTReassemblySeconds,            // reassembly timeout in seconds
  };
  return [NSData dataWithBytes:bytes length:sizeof(bytes)];
}

// publishService adds the GATT service to the peripheral.
- (void)publishService {
  if (_service != nil) {
    return;
  }
  // A characteristic with a cached value must be read-only, so the metadata is
  // answered from didReceiveReadRequest.
  CBMutableCharacteristic *metadata = [[CBMutableCharacteristic alloc]
      initWithType:[CBUUID UUIDWithString:UNBTMetadataUUID]
        properties:(CBCharacteristicPropertyRead | CBCharacteristicPropertyIndicate)
             value:nil
       permissions:CBAttributePermissionsReadable];
  _uplink = [[CBMutableCharacteristic alloc]
      initWithType:[CBUUID UUIDWithString:UNBTUplinkUUID]
        properties:(CBCharacteristicPropertyWrite | CBCharacteristicPropertyWriteWithoutResponse)
             value:nil
       permissions:CBAttributePermissionsWriteable];
  _downlink = [[CBMutableCharacteristic alloc]
      initWithType:[CBUUID UUIDWithString:UNBTDownlinkUUID]
        properties:CBCharacteristicPropertyNotify
             value:nil
       permissions:0];
  _control = [[CBMutableCharacteristic alloc]
      initWithType:[CBUUID UUIDWithString:UNBTControlUUID]
        properties:(CBCharacteristicPropertyWrite | CBCharacteristicPropertyIndicate)
             value:nil
       permissions:CBAttributePermissionsWriteable];
  CBMutableService *service = [[CBMutableService alloc] initWithType:[CBUUID UUIDWithString:UNBTServiceUUID] primary:YES];
  service.characteristics = @[ metadata, _uplink, _downlink, _control ];
  _service = service;
  [_manager addService:service];
}

- (void)peripheralManagerDidUpdateState:(CBPeripheralManager *)manager {
  UNBTLog([NSString stringWithFormat:@"peripheral state %ld", (long)manager.state]);
  switch (manager.state) {
    case CBManagerStatePoweredOn:
      [self publishService];
      break;
    case CBManagerStateUnsupported:
      [self fail:@"bluetooth peripheral mode is unsupported"];
      break;
    case CBManagerStateUnauthorized:
      [self fail:@"bluetooth permission is denied"];
      break;
    default:
      break;
  }
}

- (void)peripheralManager:(CBPeripheralManager *)peripheral didAddService:(CBService *)service error:(NSError *)error {
  if (error != nil) {
    [self fail:[NSString stringWithFormat:@"add service: %@", error.localizedDescription]];
    return;
  }
  [peripheral startAdvertising:@{CBAdvertisementDataServiceUUIDsKey : @[ [CBUUID UUIDWithString:UNBTServiceUUID] ]}];
}

- (void)peripheralManagerDidStartAdvertising:(CBPeripheralManager *)peripheral error:(NSError *)error {
  if (error != nil) {
    [self fail:[NSString stringWithFormat:@"advertise: %@", error.localizedDescription]];
    return;
  }
  UNBTLog(@"advertising the service");
  [_cond lock];
  _advertising = YES;
  if (!_centralOnly && _advertising && _subscribed && _maxWrite > 0) {
    _ready = YES;
  }
  [_cond broadcast];
  [_cond unlock];
}

- (void)peripheralManager:(CBPeripheralManager *)peripheral didReceiveReadRequest:(CBATTRequest *)request {
  if (![request.characteristic.UUID isEqual:[CBUUID UUIDWithString:UNBTMetadataUUID]]) {
    [peripheral respondToRequest:request withResult:CBATTErrorRequestNotSupported];
    return;
  }
  request.value = [self metadataValue];
  [peripheral respondToRequest:request withResult:CBATTErrorSuccess];
}

- (void)peripheralManager:(CBPeripheralManager *)peripheral didReceiveWriteRequests:(NSArray<CBATTRequest *> *)requests {
  for (CBATTRequest *request in requests) {
    NSData *value = request.value;
    if ([request.characteristic.UUID isEqual:[CBUUID UUIDWithString:UNBTUplinkUUID]]) {
      if (value.length > 0) {
        [self enqueue:value side:UNBT_SIDE_PERIPHERAL];
      }
      continue;
    }
    if ([request.characteristic.UUID isEqual:[CBUUID UUIDWithString:UNBTControlUUID]]) {
      [self handleControl:value peripheral:peripheral];
      [peripheral respondToRequest:request withResult:CBATTErrorSuccess];
    }
  }
}

// handleControl answers a handshake probe or MTU report of the central.
- (void)handleControl:(NSData *)value peripheral:(CBPeripheralManager *)peripheral {
  if (value.length == 0 || _control == nil) {
    return;
  }
  const uint8_t *bytes = value.bytes;
  if (bytes[0] == UNBTControlMTUReport) {
    if (value.length >= 3) {
      int payload = ((int)bytes[1] << 8) | (int)bytes[2];
      if (payload >= UNBTMinATTPayload && payload <= UNBTMaxATTPayload) {
        [_cond lock];
        _reportedPayload = payload;
        [_cond unlock];
      }
    }
    return;
  }
  if (bytes[0] != UNBTControlHello) {
    return;
  }
  // CoreBluetooth does not expose the negotiated ATT MTU on the peripheral
  // side, so prefer the MTU the central reported, then our own central write
  // length, then the minimum ATT payload.
  [_cond lock];
  int reported = _reportedPayload;
  [_cond unlock];
  int payload = reported > 0 ? reported : (_maxWrite > 0 ? _maxWrite : UNBTMinATTPayload);
  uint8_t ack[7] = {
      UNBTControlHelloAck,
      1, // version
      (uint8_t)(payload >> 8), (uint8_t)(payload & 0xff),
      (uint8_t)(UNBTMaxDatagram >> 8), (uint8_t)(UNBTMaxDatagram & 0xff),
      (uint8_t)UNBTMaxInFlight,
  };
  NSData *ackValue = [NSData dataWithBytes:ack length:sizeof(ack)];
  [_manager updateValue:ackValue forCharacteristic:_control onSubscribedCentrals:nil];
}

- (void)peripheralManagerIsReadyToUpdateSubscribers:(CBPeripheralManager *)peripheral {
  [_cond lock];
  _canSend[UNBT_SIDE_PERIPHERAL] = 1;
  [_cond broadcast];
  [_cond unlock];
}

- (void)centralManagerDidUpdateState:(CBCentralManager *)central {
  UNBTLog([NSString stringWithFormat:@"central state %ld", (long)central.state]);
  switch (central.state) {
    case CBManagerStatePoweredOn:
      // The service UUID may travel in the scan response, which the filtered
      // scan does not match, so every advertisement is inspected instead.
      [central scanForPeripheralsWithServices:nil options:nil];
      break;
    case CBManagerStateUnsupported:
      [self fail:@"bluetooth central mode is unsupported"];
      break;
    case CBManagerStateUnauthorized:
      [self fail:@"bluetooth permission is denied"];
      break;
    default:
      break;
  }
}

- (void)centralManager:(CBCentralManager *)central
    didDiscoverPeripheral:(CBPeripheral *)peripheral
        advertisementData:(NSDictionary<NSString *, id> *)advertisementData
                     RSSI:(NSNumber *)RSSI {
  if (_peripheral != nil) {
    return;
  }
  NSArray<CBUUID *> *services = advertisementData[CBAdvertisementDataServiceUUIDsKey];
  if (![services containsObject:[CBUUID UUIDWithString:UNBTServiceUUID]]) {
    return;
  }
  UNBTLog([NSString stringWithFormat:@"discovered %@ rssi %@", peripheral.identifier, RSSI]);
  _peripheral = peripheral;
  peripheral.delegate = self;
  [central connectPeripheral:peripheral options:nil];
}

- (void)centralManager:(CBCentralManager *)central didConnectPeripheral:(CBPeripheral *)peripheral {
  UNBTLog(@"connected");
  [central stopScan];
  [peripheral discoverServices:@[ [CBUUID UUIDWithString:UNBTServiceUUID] ]];
}

- (void)centralManager:(CBCentralManager *)central didFailToConnectPeripheral:(CBPeripheral *)peripheral error:(NSError *)error {
  [self fail:[NSString stringWithFormat:@"connect: %@", error.localizedDescription]];
}

- (void)centralManager:(CBCentralManager *)central didDisconnectPeripheral:(CBPeripheral *)peripheral error:(NSError *)error {
  if (_closed) {
    return;
  }
  [self fail:@"the link disconnected"];
}

- (void)peripheral:(CBPeripheral *)peripheral didDiscoverServices:(NSError *)error {
  if (error != nil) {
    [self fail:[NSString stringWithFormat:@"discover services: %@", error.localizedDescription]];
    return;
  }
  for (CBService *service in peripheral.services) {
    if ([service.UUID isEqual:[CBUUID UUIDWithString:UNBTServiceUUID]]) {
      [peripheral discoverCharacteristics:nil forService:service];
      return;
    }
  }
  [self fail:@"the service is missing"];
}

- (void)peripheral:(CBPeripheral *)peripheral
    didDiscoverCharacteristicsForService:(CBService *)service
                                   error:(NSError *)error {
  if (error != nil) {
    [self fail:[NSString stringWithFormat:@"discover characteristics: %@", error.localizedDescription]];
    return;
  }
  for (CBCharacteristic *characteristic in service.characteristics) {
    if ([characteristic.UUID isEqual:[CBUUID UUIDWithString:UNBTUplinkUUID]]) {
      _remoteUplink = characteristic;
    } else if ([characteristic.UUID isEqual:[CBUUID UUIDWithString:UNBTDownlinkUUID]]) {
      _remoteDownlink = characteristic;
    } else if ([characteristic.UUID isEqual:[CBUUID UUIDWithString:UNBTControlUUID]]) {
      _remoteControl = characteristic;
    } else if ([characteristic.UUID isEqual:[CBUUID UUIDWithString:UNBTMetadataUUID]]) {
      [peripheral readValueForCharacteristic:characteristic];
    }
  }
  if (_remoteUplink == nil || _remoteDownlink == nil) {
    [self fail:@"the data characteristics are missing"];
    return;
  }
  _maxWrite = (int)[peripheral maximumWriteValueLengthForType:CBCharacteristicWriteWithoutResponse];
  [peripheral setNotifyValue:YES forCharacteristic:_remoteDownlink];
  if (_remoteControl != nil) {
    [peripheral setNotifyValue:YES forCharacteristic:_remoteControl];
  }
}

- (void)peripheral:(CBPeripheral *)peripheral
    didUpdateNotificationStateForCharacteristic:(CBCharacteristic *)characteristic
                                          error:(NSError *)error {
  if (error != nil) {
    [self fail:[NSString stringWithFormat:@"subscribe: %@", error.localizedDescription]];
    return;
  }
  if (!characteristic.isNotifying) {
    return;
  }
  if ([characteristic.UUID isEqual:[CBUUID UUIDWithString:UNBTControlUUID]]) {
    [_cond lock];
    _controlReady = YES;
    if (_centralOnly && _downlinkReady && _controlReady && _maxWrite > 0) {
      _ready = YES;
    }
    [_cond broadcast];
    [_cond unlock];
    return;
  }
  if (![characteristic.UUID isEqual:[CBUUID UUIDWithString:UNBTDownlinkUUID]]) {
    return;
  }
  UNBTLog([NSString stringWithFormat:@"subscribed, central write length %d", _maxWrite]);
  [_cond lock];
  _subscribed = YES;
  _downlinkReady = YES;
  if (_centralOnly) {
    if (_downlinkReady && _controlReady && _maxWrite > 0) {
      _ready = YES;
    }
  } else if (_advertising && _subscribed && _maxWrite > 0) {
    _ready = YES;
  }
  [_cond broadcast];
  [_cond unlock];
}

- (void)peripheral:(CBPeripheral *)peripheral
    didUpdateValueForCharacteristic:(CBCharacteristic *)characteristic
                              error:(NSError *)error {
  if (error != nil || characteristic.value.length == 0) {
    return;
  }
  if ([characteristic.UUID isEqual:[CBUUID UUIDWithString:UNBTDownlinkUUID]]) {
    [self enqueue:characteristic.value side:UNBT_SIDE_CENTRAL];
    return;
  }
  if ([characteristic.UUID isEqual:[CBUUID UUIDWithString:UNBTControlUUID]]) {
    [self enqueue:characteristic.value side:UNBT_SIDE_CONTROL];
  }
}

- (void)peripheral:(CBPeripheral *)peripheral
    didWriteValueForCharacteristic:(CBCharacteristic *)characteristic
                             error:(NSError *)error {
  [_cond lock];
  if (_controlPending) {
    _controlPending = NO;
    _controlStatus = error == nil ? UNBT_OK : UNBT_ERR_STATE;
    [_cond broadcast];
  }
  [_cond unlock];
  if (error != nil) {
    UNBTLog([NSString stringWithFormat:@"control write: %@", error.localizedDescription]);
  }
}

- (void)peripheralIsReadyToSendWriteWithoutResponse:(CBPeripheral *)peripheral {
  [_cond lock];
  _canSend[UNBT_SIDE_CENTRAL] = 1;
  [_cond broadcast];
  [_cond unlock];
}

// enqueue appends one fragment to the queue of one side.
- (void)enqueue:(NSData *)data side:(int)side {
  [_cond lock];
  NSMutableArray<NSData *> *queue = _inbound[side];
  if (!_closed && queue.count < UNBTInboundLimit) {
    [queue addObject:data];
    [_cond broadcast];
  } else {
    if (!_closed) {
      _reason = @"the reader queue overflowed";
    }
    _closed = YES;
    [_cond broadcast];
    dispatch_async(_queue, ^{
      [self shutdown];
    });
  }
  [_cond unlock];
}

// writeControl writes one control message with a response and waits for the
// write callback.
- (int)writeControl:(NSData *)data timeout:(int)timeoutMS {
  NSDate *deadline = [NSDate dateWithTimeIntervalSinceNow:timeoutMS / 1000.0];
  [_cond lock];
  _controlPending = YES;
  _controlStatus = UNBT_ERR_TIMEOUT;
  [_cond unlock];

  __block BOOL sent = NO;
  dispatch_sync(_queue, ^{
    if (_closed || _peripheral == nil || _remoteControl == nil) {
      return;
    }
    sent = YES;
    [_peripheral writeValue:data forCharacteristic:_remoteControl type:CBCharacteristicWriteWithResponse];
  });
  if (!sent) {
    [_cond lock];
    _controlPending = NO;
    [_cond unlock];
    return UNBT_ERR_CLOSED;
  }

  [_cond lock];
  while (_controlPending && !_closed) {
    if (![_cond waitUntilDate:deadline]) {
      _controlPending = NO;
      break;
    }
  }
  int status = _closed && _controlPending ? UNBT_ERR_CLOSED : _controlStatus;
  _controlPending = NO;
  [_cond unlock];
  return status;
}

- (int)readSide:(int)side into:(void *)buf cap:(int)cap timeout:(int)timeoutMS {
  NSDate *deadline = [NSDate dateWithTimeIntervalSinceNow:timeoutMS / 1000.0];
  [_cond lock];
  int status = UNBT_ERR_CLOSED;
  for (;;) {
    NSMutableArray<NSData *> *queue = _inbound[side];
    if (queue.count > 0) {
      NSData *data = queue.firstObject;
      [queue removeObjectAtIndex:0];
      NSUInteger copied = MIN((NSUInteger)cap, data.length);
      if (copied > 0) {
        memcpy(buf, data.bytes, copied);
      }
      status = (int)copied;
      break;
    }
    if (_closed) {
      status = UNBT_ERR_CLOSED;
      break;
    }
    if (![_cond waitUntilDate:deadline]) {
      status = UNBT_ERR_TIMEOUT;
      break;
    }
  }
  [_cond unlock];
  return status;
}

- (int)writeSide:(int)side data:(NSData *)data timeout:(int)timeoutMS {
  NSDate *deadline = [NSDate dateWithTimeIntervalSinceNow:timeoutMS / 1000.0];
  if (side == UNBT_SIDE_CENTRAL) {
    // Pipeline the writes: the readiness callback is an event-level signal, so
    // it is only awaited when the controller is full.
    for (;;) {
      __block BOOL wrote = NO;
      __block BOOL closed = NO;
      dispatch_sync(_queue, ^{
        if (_closed || _peripheral == nil || _remoteUplink == nil) {
          closed = YES;
          return;
        }
        if (!_peripheral.canSendWriteWithoutResponse) {
          [_cond lock];
          _canSend[UNBT_SIDE_CENTRAL] = 0;
          [_cond unlock];
          return;
        }
        [_peripheral writeValue:data forCharacteristic:_remoteUplink type:CBCharacteristicWriteWithoutResponse];
        wrote = YES;
      });
      if (wrote) {
        return UNBT_OK;
      }
      if (closed) {
        return UNBT_ERR_CLOSED;
      }
      [_cond lock];
      while (!_closed && !_canSend[UNBT_SIDE_CENTRAL]) {
        if (![_cond waitUntilDate:deadline]) {
          [_cond unlock];
          return UNBT_ERR_TIMEOUT;
        }
      }
      BOOL stopped = _closed;
      _canSend[UNBT_SIDE_CENTRAL] = 0;
      [_cond unlock];
      if (stopped) {
        return UNBT_ERR_CLOSED;
      }
    }
  }

  for (;;) {
    [_cond lock];
    while (!_closed && !_canSend[side]) {
      if (![_cond waitUntilDate:deadline]) {
        [_cond unlock];
        return UNBT_ERR_TIMEOUT;
      }
    }
    if (_closed) {
      [_cond unlock];
      return UNBT_ERR_CLOSED;
    }
    _canSend[side] = 0;
    [_cond unlock];

    __block BOOL accepted = NO;
    dispatch_sync(_queue, ^{
      accepted = [self sendNow:side data:data];
    });
    if (accepted) {
      return UNBT_OK;
    }
  }
}

// sendNow hands one fragment to the controller. It runs on the link queue.
- (BOOL)sendNow:(int)side data:(NSData *)data {
  if (_closed) {
    return YES;
  }
  switch (side) {
    case UNBT_SIDE_CENTRAL:
      if (_peripheral == nil || _remoteUplink == nil) {
        return YES;
      }
      [_peripheral writeValue:data forCharacteristic:_remoteUplink type:CBCharacteristicWriteWithoutResponse];
      return YES;
    case UNBT_SIDE_PERIPHERAL:
      if (_downlink == nil) {
        return YES;
      }
      return [_manager updateValue:data forCharacteristic:_downlink onSubscribedCentrals:nil];
    default:
      return YES;
  }
}

@end

// UNBTInitRegistry returns the registry and its lock.
static void UNBTInitRegistry(void) {
  static dispatch_once_t once;
  dispatch_once(&once, ^{
    gLinks = [NSMutableDictionary dictionary];
    gLinksLock = [[NSLock alloc] init];
  });
}

// UNBTLookup returns the live link of an identifier.
static UNBTLink *UNBTLookup(int linkID) {
  UNBTInitRegistry();
  [gLinksLock lock];
  UNBTLink *link = gLinks[@(linkID)];
  [gLinksLock unlock];
  return link;
}

// UNBTRemove takes a link out of the registry.
static UNBTLink *UNBTRemove(int linkID) {
  UNBTInitRegistry();
  [gLinksLock lock];
  UNBTLink *link = gLinks[@(linkID)];
  [gLinks removeObjectForKey:@(linkID)];
  [gLinksLock unlock];
  return link;
}

int unbt_link_open(int link_id, int timeout_ms, int64_t *setup_us, int *max_write, int *peer_payload) {
  UNBTLink *link = [[UNBTLink alloc] initWithID:link_id centralOnly:NO];
  UNBTInitRegistry();
  [gLinksLock lock];
  gLinks[@(link_id)] = link;
  [gLinksLock unlock];

  NSTimeInterval started = [NSDate timeIntervalSinceReferenceDate];
  NSDate *deadline = [NSDate dateWithTimeIntervalSinceNow:timeout_ms / 1000.0];
  int status = [link waitUntilReady:deadline];
  if (status != UNBT_OK) {
    UNBTRemove(link_id);
    [link shutdownSync];
    return status;
  }
  if (setup_us != NULL) {
    *setup_us = (int64_t)(([NSDate timeIntervalSinceReferenceDate] - started) * 1000000.0);
  }
  if (max_write != NULL) {
    *max_write = link.maxWrite;
  }
  if (peer_payload != NULL) {
    *peer_payload = link.peerPayload;
  }
  return UNBT_OK;
}

int unbt_central_open(int link_id, int timeout_ms, int64_t *setup_us, int *max_write) {
  UNBTLink *link = [[UNBTLink alloc] initWithID:link_id centralOnly:YES];
  UNBTInitRegistry();
  [gLinksLock lock];
  gLinks[@(link_id)] = link;
  [gLinksLock unlock];

  NSTimeInterval started = [NSDate timeIntervalSinceReferenceDate];
  NSDate *deadline = [NSDate dateWithTimeIntervalSinceNow:timeout_ms / 1000.0];
  int status = [link waitUntilReady:deadline];
  if (status != UNBT_OK) {
    UNBTRemove(link_id);
    [link shutdownSync];
    return status;
  }
  if (setup_us != NULL) {
    *setup_us = (int64_t)(([NSDate timeIntervalSinceReferenceDate] - started) * 1000000.0);
  }
  if (max_write != NULL) {
    *max_write = link.maxWrite;
  }
  return UNBT_OK;
}

int unbt_central_control(int link_id, const void *data, int len, int timeout_ms) {
  UNBTLink *link = UNBTLookup(link_id);
  if (link == nil) {
    return UNBT_ERR_CLOSED;
  }
  return [link writeControl:[NSData dataWithBytes:data length:(NSUInteger)len] timeout:timeout_ms];
}

int unbt_link_write(int link_id, int side, const void *data, int len, int timeout_ms) {
  UNBTLink *link = UNBTLookup(link_id);
  if (link == nil) {
    return UNBT_ERR_CLOSED;
  }
  NSData *payload = [NSData dataWithBytes:data length:(NSUInteger)len];
  return [link writeSide:side data:payload timeout:timeout_ms];
}

int unbt_link_read(int link_id, int side, void *buf, int cap, int timeout_ms) {
  UNBTLink *link = UNBTLookup(link_id);
  if (link == nil) {
    return UNBT_ERR_CLOSED;
  }
  return [link readSide:side into:buf cap:cap timeout:timeout_ms];
}

void unbt_link_close(int link_id) {
  UNBTLink *link = UNBTRemove(link_id);
  if (link == nil) {
    return;
  }
  [link shutdownSync];
}

int unbt_link_reason(int link_id, char *buf, int cap) {
  if (buf == NULL || cap <= 0) {
    return 0;
  }
  buf[0] = '\0';
  UNBTLink *link = UNBTLookup(link_id);
  NSString *reason = link.reason;
  if (reason == nil) {
    return 0;
  }
  const char *utf8 = [reason UTF8String];
  if (utf8 == NULL) {
    return 0;
  }
  size_t len = strlen(utf8);
  if (len >= (size_t)cap) {
    len = (size_t)cap - 1;
  }
  memcpy(buf, utf8, len);
  buf[len] = '\0';
  return (int)len;
}
