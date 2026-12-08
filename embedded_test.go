package di

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

type embeddedDependency struct{ _ int } // non-zero size gives each instance its own address

type embeddedRequestDependency struct {
	_ Scope `di.scope:"request"`
}

type EmbeddedBase struct {
	Dependency *embeddedDependency `di.inject:""`
}

type EmbeddedRequestBase struct {
	Request *embeddedRequestDependency `di.inject:"request"`
}

// An injection error inside an embedded struct must fail startup, exactly as
// it does for the bean's own fields, instead of leaving the field nil.
func TestEmbeddedInjectionErrorsFailInitialization(t *testing.T) {
	for _, test := range []struct {
		name     string
		beanType reflect.Type
		expected string
	}{
		{"missing dependency", reflect.TypeFor[*struct{ EmbeddedBase }](), "no candidates found for the injection"},
		{"request-scoped dependency", reflect.TypeFor[*struct{ EmbeddedRequestBase }](), requestScopedBeansCantBeInjected},
	} {
		t.Run(test.name, func(t *testing.T) {
			defer resetContainer()
			_, err := RegisterBean("request", reflect.TypeFor[*embeddedRequestDependency]())
			require.NoError(t, err)
			_, err = RegisterBean("bean", test.beanType)
			require.NoError(t, err)
			require.EqualError(t, InitializeContainer(), test.expected)
		})
	}
}

type embeddedUnexportedBase struct {
	Dependency *embeddedDependency `di.inject:""`
	dependency *embeddedDependency `di.inject:""`
}

// Embedding a struct of an unexported type makes the embedded field itself
// unexported. Injection must reach its fields instead of panicking in reflect.
func TestInjectionIntoEmbeddedStructOfUnexportedType(t *testing.T) {
	defer resetContainer()
	type bean struct{ embeddedUnexportedBase }
	_, err := RegisterBean("dependency", reflect.TypeFor[*embeddedDependency]())
	require.NoError(t, err)
	_, err = RegisterBean("bean", reflect.TypeFor[*bean]())
	require.NoError(t, err)
	require.NoError(t, InitializeContainer())
	instance := GetInstance("bean").(*bean)
	dependency := GetInstance("dependency")
	require.Same(t, dependency, instance.Dependency)
	require.Same(t, dependency, instance.dependency)
}

type EmbeddedInvalidBase struct {
	Value string `di.inject:""`
}

type EmbeddedInvalidMapBase struct {
	Values map[int]*embeddedDependency `di.inject:""`
}

type EmbeddedNestedInvalidBase struct{ EmbeddedInvalidBase }

// RegisterBean must reject an unsupported di.inject field inside an embedded
// struct, as it does for the bean's own fields, and keep the previous bean.
func TestRegisterBeanRejectsUnsupportedEmbeddedFields(t *testing.T) {
	for _, beanType := range []reflect.Type{
		reflect.TypeFor[*struct{ EmbeddedInvalidBase }](),
		reflect.TypeFor[*struct{ EmbeddedInvalidMapBase }](),
		reflect.TypeFor[*struct{ EmbeddedNestedInvalidBase }](),
	} {
		t.Run(beanType.String(), func(t *testing.T) {
			defer resetContainer()
			original := new(string)
			_, err := RegisterBeanInstance("bean", original)
			require.NoError(t, err)
			overwritten, err := RegisterBean("bean", beanType)
			require.False(t, overwritten)
			require.EqualError(t, err, unsupportedDependencyType)
			require.NoError(t, InitializeContainer())
			require.Same(t, original, GetInstance("bean"))
		})
	}
}

type EmbeddedPointerBase struct {
	*EmbeddedPointerBase
	*EmbeddedBase
}

type EmbeddedRecursivePointer struct {
	*EmbeddedRecursivePointer
	Name string
}

// A container-allocated bean has nil embedded pointers, so di.inject fields
// reachable only through an untagged embedded pointer would silently stay
// unset. RegisterBean must reject such types, including recursive embeddings.
func TestRegisterBeanRejectsInjectionThroughEmbeddedPointers(t *testing.T) {
	for _, beanType := range []reflect.Type{
		reflect.TypeFor[*struct{ *EmbeddedBase }](),
		reflect.TypeFor[*struct{ EmbeddedPointerBase }](),
		reflect.TypeFor[*struct{ *EmbeddedPointerBase }](),
	} {
		t.Run(beanType.String(), func(t *testing.T) {
			defer resetContainer()
			overwritten, err := RegisterBean("bean", beanType)
			require.False(t, overwritten)
			require.EqualError(t, err, embeddedPointersCantBeInjected)
		})
	}
}

// Embedded pointers without injectable fields are left alone, and a tagged
// embedded pointer or interface is an ordinary dependency.
func TestEmbeddedPointersAndInterfaces(t *testing.T) {
	defer resetContainer()
	type bean struct {
		*EmbeddedRecursivePointer
		*EmbeddedBase `di.inject:"base"`
		someInterface `di.inject:"other"`
	}
	_, err := RegisterBean("dependency", reflect.TypeFor[*embeddedDependency]())
	require.NoError(t, err)
	_, err = RegisterBean("base", reflect.TypeFor[*EmbeddedBase]())
	require.NoError(t, err)
	_, err = RegisterBean("other", reflect.TypeFor[*otherBean]())
	require.NoError(t, err)
	_, err = RegisterBean("bean", reflect.TypeFor[*bean]())
	require.NoError(t, err)
	require.NoError(t, InitializeContainer())
	instance := GetInstance("bean").(*bean)
	require.Nil(t, instance.EmbeddedRecursivePointer)
	require.Same(t, GetInstance("base"), instance.EmbeddedBase)
	require.Same(t, GetInstance("dependency"), instance.Dependency)
	require.Same(t, GetInstance("other"), instance.someInterface)
}

type EmbeddedLevel3 struct {
	Dependency3 *embeddedDependency `di.inject:"dependency"`
	Missing     someInterface       `di.inject:"missing" di.optional:"true"`
}

type EmbeddedLevel2 struct {
	EmbeddedLevel3
	Dependency2 *embeddedDependency   `di.inject:""`
	All         []*embeddedDependency `di.inject:""`
}

type embeddedLevel1 struct {
	EmbeddedLevel2
	dependency1 *embeddedDependency `di.inject:""`
}

func (l *embeddedLevel1) embeddedDependencies() []*embeddedDependency {
	return []*embeddedDependency{l.dependency1, l.Dependency2, l.Dependency3, l.All[0]}
}

type embeddedSingleton struct {
	_ Scope `di.scope:"singleton"`
	embeddedLevel1
}

type embeddedPrototype struct {
	_ Scope `di.scope:"prototype"`
	embeddedLevel1
}

type embeddedRequest struct {
	_ Scope `di.scope:"request"`
	embeddedLevel1
}

// Fields of structs embedded by value, at any depth and with any visibility,
// are injected like the bean's own fields in every scope, including optional
// fields and collections.
func TestInjectionIntoNestedEmbeddedStructsForEveryScope(t *testing.T) {
	for _, test := range []struct {
		beanType reflect.Type
		resolve  func() any
	}{
		{reflect.TypeFor[*embeddedSingleton](), func() any { return GetInstance("bean") }},
		{reflect.TypeFor[*embeddedPrototype](), func() any { return GetInstance("bean") }},
		{reflect.TypeFor[*embeddedRequest](), func() any { return getRequestBeanInstance(context.Background(), "bean") }},
	} {
		t.Run(test.beanType.String(), func(t *testing.T) {
			defer resetContainer()
			_, err := RegisterBean("dependency", reflect.TypeFor[*embeddedDependency]())
			require.NoError(t, err)
			_, err = RegisterBean("bean", test.beanType)
			require.NoError(t, err)
			require.NoError(t, InitializeContainer())
			bean := test.resolve().(interface{ embeddedDependencies() []*embeddedDependency })
			dependency := GetInstance("dependency")
			for _, injected := range bean.embeddedDependencies() {
				require.Same(t, dependency, injected)
			}
		})
	}
}

type EmbeddedClashFirst struct {
	Dependency *embeddedDependency `di.inject:"first"`
}

type EmbeddedClashSecond struct {
	Dependency *embeddedDependency `di.inject:"second"`
}

// Promoted field names may clash or be shadowed; every field is still a
// distinct field and receives its own dependency.
func TestEmbeddedFieldsWithClashingNames(t *testing.T) {
	defer resetContainer()
	type bean struct {
		EmbeddedClashFirst
		EmbeddedClashSecond
		Dependency *embeddedDependency `di.inject:"third"`
	}
	for _, id := range []string{"first", "second", "third"} {
		_, err := RegisterBean(id, reflect.TypeFor[*embeddedDependency]())
		require.NoError(t, err)
	}
	_, err := RegisterBean("bean", reflect.TypeFor[*bean]())
	require.NoError(t, err)
	require.NoError(t, InitializeContainer())
	instance := GetInstance("bean").(*bean)
	require.Same(t, GetInstance("first"), instance.EmbeddedClashFirst.Dependency)
	require.Same(t, GetInstance("second"), instance.EmbeddedClashSecond.Dependency)
	require.Same(t, GetInstance("third"), instance.Dependency)
}

type EmbeddedPrototypeScope struct {
	_ Scope `di.scope:"prototype"`
}

// Scope tags are read from the bean's own fields only.
func TestEmbeddedScopeTagIsIgnored(t *testing.T) {
	defer resetContainer()
	_, err := RegisterBean("bean", reflect.TypeFor[*struct{ EmbeddedPrototypeScope }]())
	require.NoError(t, err)
	require.Equal(t, Singleton, GetBeanScopes()["bean"])
}

type embeddedClosablePrototype struct {
	_      Scope `di.scope:"prototype"`
	closed *atomic.Int32
}

func (p *embeddedClosablePrototype) Close() error {
	p.closed.Add(1)
	return nil
}

type EmbeddedPrototypeBase struct {
	Prototype *embeddedClosablePrototype `di.inject:""`
}

type embeddedFailingPrototype struct {
	_ Scope `di.scope:"prototype"`
	EmbeddedPrototypeBase
}

func (*embeddedFailingPrototype) PostConstruct() error { return errors.New("failed") }

// Prototypes injected into embedded fields belong to the resolution like any
// other dependency, so a failed resolution closes them.
func TestFailedResolutionClosesEmbeddedPrototypeDependencies(t *testing.T) {
	defer resetContainer()
	var closed atomic.Int32
	require.NoError(t, RegisterBeanPostprocessor(reflect.TypeFor[*embeddedClosablePrototype](), func(bean any) error {
		bean.(*embeddedClosablePrototype).closed = &closed
		return nil
	}))
	_, err := RegisterBean("prototype", reflect.TypeFor[*embeddedClosablePrototype]())
	require.NoError(t, err)
	_, err = RegisterBean("bean", reflect.TypeFor[*embeddedFailingPrototype]())
	require.NoError(t, err)
	require.NoError(t, InitializeContainer())
	_, err = GetInstanceSafe("bean")
	require.EqualError(t, err, "failed")
	require.Equal(t, int32(1), closed.Load())
}

type embeddedConcurrentPrototype struct {
	_ Scope `di.scope:"prototype"`
	EmbeddedBase
}

// Concurrent resolutions inject embedded fields of their own instances.
func TestConcurrentInjectionIntoEmbeddedStructs(t *testing.T) {
	defer resetContainer()
	_, err := RegisterBean("dependency", reflect.TypeFor[*embeddedDependency]())
	require.NoError(t, err)
	_, err = RegisterBean("bean", reflect.TypeFor[*embeddedConcurrentPrototype]())
	require.NoError(t, err)
	require.NoError(t, InitializeContainer())
	dependency := GetInstance("dependency")
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			instance, err := GetInstanceSafe("bean")
			if err == nil && instance.(*embeddedConcurrentPrototype).Dependency != dependency {
				err = errors.New("embedded dependency was not injected")
			}
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}
